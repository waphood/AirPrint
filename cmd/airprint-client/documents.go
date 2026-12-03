package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"airprint-bridge/internal/pcprint"
)

func officeDocument(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".doc", ".docx", ".odt", ".rtf", ".xls", ".xlsx", ".ods", ".csv", ".ppt", ".pptx", ".odp", ".txt":
		return true
	}
	return false
}

func libreOffice() string {
	if runtime.GOOS == "windows" {
		return windowsLibreOffice()
	}
	if path, err := exec.LookPath("soffice"); err == nil {
		return path
	}
	if runtime.GOOS == "darwin" {
		path := "/Applications/LibreOffice.app/Contents/MacOS/soffice"
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path
		}
	}
	return ""
}

func windowsLibreOffice() string {
	if path, err := exec.LookPath("soffice.com"); err == nil {
		return path
	}
	for _, variable := range []string{"ProgramW6432", "ProgramFiles", "ProgramFiles(x86)"} {
		if root := os.Getenv(variable); root != "" {
			path := filepath.Join(root, "LibreOffice", "program", "soffice.com")
			if stat, err := os.Stat(path); err == nil && stat.Mode().IsRegular() {
				return path
			}
		}
	}
	return ""
}

func convertDocument(ctx context.Context, file printFile) (printFile, func(), error) {
	undo := func() {}
	if file.format != "" {
		return file, undo, nil
	}
	converter := libreOffice()
	if converter == "" {
		return printFile{}, undo, errors.New("Установите LibreOffice на клиенте или сохраните документ в PDF.")
	}
	tmp, err := os.MkdirTemp("", "AirPrintClient-")
	if err != nil {
		return printFile{}, undo, err
	}
	cleanup := func() { _ = os.RemoveAll(tmp) }
	path := filepath.Join(tmp, "document"+filepath.Ext(file.path))
	err = copyOfficeFile(file, path)
	if err != nil {
		cleanup()
		return printFile{}, undo, errors.New("Документ изменился или недоступен.")
	}
	// The profile is isolated from other LibreOffice sessions.
	profilePath := filepath.ToSlash(filepath.Join(tmp, "profile"))
	if !strings.HasPrefix(profilePath, "/") {
		profilePath = "/" + profilePath
	}
	profile := (&url.URL{Scheme: "file", Path: profilePath}).String()
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, converter, "-env:UserInstallation="+profile, "--headless", "--norestore",
		"--convert-to", "pdf", "--outdir", tmp, path)
	hideConsole(cmd)
	if err := cmd.Run(); err != nil {
		cleanup()
		return printFile{}, undo, fmt.Errorf("LibreOffice не смог преобразовать документ в PDF: %w", err)
	}
	out := filepath.Join(tmp, "document.pdf")
	doc, err := os.Stat(out)
	if err != nil || doc.Size() < 1 || doc.Size() > pcprint.MaxDocument {
		cleanup()
		return printFile{}, undo, errors.New("Экспорт PDF не удался или получившийся файл больше 128 МБ.")
	}
	return printFile{out, pcprint.PDF, doc.Size()}, cleanup, nil
}

func copyOfficeFile(file printFile, path string) error {
	input, err := os.Open(file.path)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.Create(path)
	if err != nil {
		return err
	}
	n, err := io.Copy(output, io.LimitReader(input, file.size+1))
	closeErr := output.Close()
	if err != nil {
		return err
	}
	if n != file.size {
		return errors.New("document size changed")
	}
	return closeErr
}
