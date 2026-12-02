package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"net"
	"net/http"
	"os"

	"airprint-bridge/internal/pcprint"
)

func localPeer(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return false
	}
	return pcprint.OnLink(net.ParseIP(host))
}

func (b *bridge) servePCPrint(w http.ResponseWriter, r *http.Request) {
	if !localPeer(r.RemoteAddr) {
		http.Error(w, "outside-local-network", http.StatusForbidden)
		return
	}
	p := b.selected.Load()
	enabled := b.pcEnabled.Load()
	if r.Method == http.MethodGet {
		name, _ := os.Hostname()
		info := pcprint.Host{Version: pcprint.Version, Name: name, Enabled: enabled}
		if p != nil {
			info.Printer = p.name
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(info)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method-not-allowed", http.StatusMethodNotAllowed)
		return
	}
	if !enabled || r.Header.Get(pcprint.Header) != pcprint.Version {
		http.Error(w, "client-printing-disabled", http.StatusForbidden)
		return
	}
	if p == nil {
		http.Error(w, "no-printer", http.StatusServiceUnavailable)
		return
	}
	format := r.Header.Get("Content-Type")
	if format != pcprint.PDF && pcprint.ImageSuffix(format) == "" {
		http.Error(w, "unsupported-file", http.StatusUnsupportedMediaType)
		return
	}
	if r.ContentLength <= 0 {
		http.Error(w, "missing-file-length", http.StatusLengthRequired)
		return
	}
	if r.ContentLength > pcprint.MaxDocument {
		http.Error(w, "file-too-large", http.StatusRequestEntityTooLarge)
		return
	}
	select {
	case b.busy <- struct{}{}:
		defer func() { <-b.busy }()
	default:
		http.Error(w, "printer-busy", http.StatusConflict)
		return
	}
	body := http.MaxBytesReader(w, r.Body, pcprint.MaxDocument)
	if err := b.print(r.Context(), *p, body, format, options{copies: 1, paper: "A4", mono: !p.color}); err != nil {
		log.Printf("PC print failed: %v", err)
		if errors.Is(err, errInvalidImage) {
			http.Error(w, "invalid-image", http.StatusUnprocessableEntity)
		} else {
			http.Error(w, "print-failed", http.StatusInternalServerError)
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var errInvalidImage = errors.New("invalid or oversized print image")

func writePrintImage(dst *os.File, src io.Reader, format string) error {
	limited := &io.LimitedReader{R: src, N: pcprint.MaxDocument + 1}
	buffered := bufio.NewReader(limited)
	magic, err := buffered.Peek(8)
	if err != nil || http.DetectContentType(magic) != format {
		return errInvalidImage
	}
	if _, err := io.Copy(dst, buffered); err != nil {
		return err
	}
	if limited.N == 0 {
		return errInvalidImage
	}
	if _, err := dst.Seek(0, io.SeekStart); err != nil {
		return err
	}
	size, _, err := image.DecodeConfig(dst)
	if err != nil || size.Width <= 0 || size.Height <= 0 ||
		size.Width > 16000 || size.Height > 16000 || int64(size.Width)*int64(size.Height) > 40_000_000 {
		return errInvalidImage
	}
	return nil
}
