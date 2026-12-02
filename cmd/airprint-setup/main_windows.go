package main

//go:generate go run github.com/akavel/rsrc@v0.10.2 -arch amd64 -manifest ../airprint-client/client.manifest -ico ../../tray.ico -o setup_windows_amd64.syso

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"
	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

func main() {
	runtime.LockOSThread()
	if err := openSetup(); err != nil {
		walk.MsgBox(nil, "AirPrint Bridge", err.Error(), walk.MsgBoxIconError)
	}
}

func openSetup() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	uninstall := strings.EqualFold(filepath.Base(exe), "Uninstall.exe")
	payload := filepath.Join(filepath.Dir(exe), "Program")
	title, detail := "Установить AirPrint Bridge", "Выберите, как будет использоваться этот компьютер."
	script := "Install.ps1"
	if uninstall {
		title, detail = "Удалить AirPrint Bridge", "Будут удалены хост, клиент и их настройки."
		script = "Uninstall.ps1"
	}
	if _, err := os.Stat(filepath.Join(payload, script)); err != nil {
		return fmt.Errorf("Распакуйте весь архив, включая папку Program, и запустите приложение снова.")
	}
	var (
		window   *walk.MainWindow
		actions  *walk.Composite
		status   *walk.Label
		progress *walk.ProgressBar
		running  bool
	)
	start := func(role string) {
		if running {
			return
		}
		system, err := windows.GetSystemDirectory()
		if err != nil {
			walk.MsgBox(window, title, err.Error(), walk.MsgBoxIconError)
			return
		}
		args := []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", filepath.Join(payload, script)}
		if uninstall {
			args = append(args, "-Confirmed")
		} else {
			args = append(args, "-Role", role)
		}
		running = true
		actions.SetEnabled(false)
		_ = progress.SetMarqueeMode(true)
		_ = status.SetText("Выполняется… Подтвердите запрос Windows, если он появится.")
		go func() {
			text, err := runSetup(system, args)
			if err == nil && !uninstall {
				if launchErr := launchInstalled(role); launchErr != nil {
					text += "\nAIRPRINT_START_FAILED"
				}
			}
			window.Synchronize(func() {
				running = false
				_ = progress.SetMarqueeMode(false)
				if err != nil {
					_ = status.SetText("Операция не завершена.")
					actions.SetEnabled(true)
					if text == "" {
						text = err.Error()
					}
					walk.MsgBox(window, title, text, walk.MsgBoxIconError)
					return
				}
				if strings.Contains(text, "AIRPRINT_UPDATE_TASK_UNAVAILABLE") {
					walk.MsgBox(window, title, "Установка завершена. Планировщик не настроил автообновление.", walk.MsgBoxIconWarning)
				} else if strings.Contains(text, "AIRPRINT_START_FAILED") {
					walk.MsgBox(window, title, "Установка завершена. Откройте приложение из меню «Пуск».", walk.MsgBoxIconInformation)
				} else {
					_ = status.SetText("Готово.")
					walk.MsgBox(window, title, "Готово.", walk.MsgBoxIconInformation)
				}
				_ = window.Close()
			})
		}()
	}

	buttons := []Widget{
		PushButton{Text: "Клиент", ToolTipText: "Отправлять файлы на другой ПК", OnClicked: func() { start("1") }},
		PushButton{Text: "Хост с принтером", OnClicked: func() { start("2") }},
		PushButton{Text: "Оба компонента", OnClicked: func() { start("3") }},
	}
	if uninstall {
		buttons = []Widget{
			PushButton{Text: "Отмена", OnClicked: func() { _ = window.Close() }},
			PushButton{Text: "Удалить утилиту", OnClicked: func() { start("") }},
		}
	}
	err = (MainWindow{
		AssignTo: &window,
		Title:    title,
		Size:     Size{Width: 470, Height: 225},
		MinSize:  Size{Width: 470, Height: 225},
		Font:     Font{Family: "Segoe UI", PointSize: 10},
		Layout:   VBox{Margins: Margins{Left: 19, Right: 19, Top: 16, Bottom: 16}, Spacing: 10},
		Children: []Widget{
			Label{Text: title, Font: Font{Family: "Segoe UI", PointSize: 17, Bold: true}},
			Label{Text: detail},
			Composite{AssignTo: &actions, Layout: HBox{MarginsZero: true}, Children: buttons},
			ProgressBar{AssignTo: &progress},
			Label{AssignTo: &status, Text: " "},
		},
	}).Create()
	if err != nil {
		return err
	}
	style := win.GetWindowLong(window.Handle(), win.GWL_STYLE)
	win.SetWindowLong(window.Handle(), win.GWL_STYLE, style&^(win.WS_THICKFRAME|win.WS_MAXIMIZEBOX))
	window.Closing().Attach(func(cancel *bool, _ walk.CloseReason) {
		*cancel = running
	})
	window.Run()
	return nil
}

func runSetup(system string, args []string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	output, err := os.CreateTemp("", "AirPrintSetup-*.log")
	if err != nil {
		return "", err
	}
	defer os.Remove(output.Name())
	errorPath := output.Name() + ".error"
	defer os.Remove(errorPath)
	defer output.Close()
	command := exec.CommandContext(ctx, filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"), args...)
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	// A file lets Wait finish even if an elevated helper inherits its output handle.
	command.Stdout, command.Stderr = output, output
	command.Env = append(os.Environ(), "AIRPRINT_SETUP_ERROR_FILE="+errorPath)
	err = command.Run()
	if ctx.Err() != nil {
		return "Истекло время ожидания. Проверьте подключение к интернету и подтвердите запрос Windows при повторной установке.", ctx.Err()
	}
	if err != nil {
		if message, readErr := os.ReadFile(errorPath); readErr == nil {
			return strings.TrimSpace(strings.TrimPrefix(string(message), "\ufeff")), err
		}
	}
	_, _ = output.Seek(0, io.SeekStart)
	text, _ := io.ReadAll(io.LimitReader(output, 32<<10))
	return strings.TrimSpace(string(text)), err
}

func launchInstalled(role string) error {
	root := filepath.Join(os.Getenv("LOCALAPPDATA"), "AirPrintBridge")
	var startErr error
	for _, app := range []struct {
		file   string
		wanted bool
	}{
		{"AirPrintBridge.exe", role == "2" || role == "3"},
		{"AirPrintClient.exe", role == "1" || role == "3"},
	} {
		if !app.wanted {
			continue
		}
		command := exec.Command(filepath.Join(root, app.file))
		command.Dir = root
		if err := command.Start(); err != nil {
			startErr = err
		} else {
			_ = command.Process.Release()
		}
	}
	return startErr
}
