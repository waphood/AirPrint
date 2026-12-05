package main

import (
	"bufio"
	"context"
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
	"slices"
	"strconv"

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
		info := pcprint.Host{Version: pcprint.Version, Name: name, Enabled: enabled, Confirmation: b.pcConfirm.Load()}
		if p != nil {
			info.Printer = p.name
			info.Papers = p.papers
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
	opts := options{copies: 1, paper: "A4", mono: !p.color}
	paper, copies := r.Header.Get(pcprint.PaperHeader), r.Header.Get(pcprint.CopiesHeader)
	if paper != "" || copies != "" {
		count, err := strconv.Atoi(copies)
		if err != nil || count < 1 || count > 99 || format != pcprint.PDF ||
			!slices.Contains(p.papers, paper) {
			http.Error(w, "unsupported-layout", http.StatusBadRequest)
			return
		}
		opts.paper, opts.copies, opts.layout = paper, count, true
	}

	select {
	case b.busy <- struct{}{}:
		defer func() { <-b.busy }()
	default:
		http.Error(w, "printer-busy", http.StatusConflict)
		return
	}
	body := http.MaxBytesReader(w, r.Body, pcprint.MaxDocument)
	opts.beforePrint = func(ctx context.Context) error {
		if !b.pcEnabled.Load() {
			return errClientPrintingDisabled
		}
		if b.pcConfirm.Load() {
			if b.confirmPrint == nil {
				return errConfirmationUnavailable
			}
			peer, _, _ := net.SplitHostPort(r.RemoteAddr)
			if err := b.confirmPrint(ctx, peer, p.name, r.ContentLength); err != nil {
				return err
			}
			if !b.pcEnabled.Load() {
				return errClientPrintingDisabled
			}
		}
		return nil
	}
	if err := b.print(r.Context(), *p, body, format, opts); err != nil {
		switch {
		case errors.Is(err, errClientPrintingDisabled):
			http.Error(w, "client-printing-disabled", http.StatusForbidden)
		case errors.Is(err, errPrintDeclined):
			http.Error(w, "print-declined", http.StatusForbidden)
		case errors.Is(err, errConfirmationExpired):
			http.Error(w, "confirmation-expired", http.StatusRequestTimeout)
		case errors.Is(err, errConfirmationUnavailable):
			http.Error(w, "confirmation-unavailable", http.StatusServiceUnavailable)
		case errors.Is(err, errInvalidImage):
			http.Error(w, "invalid-image", http.StatusUnprocessableEntity)
		default:
			log.Printf("PC print failed: %v", err)
			http.Error(w, "print-failed", http.StatusInternalServerError)
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var (
	errInvalidImage            = errors.New("invalid or oversized print image")
	errClientPrintingDisabled  = errors.New("PC client printing disabled")
	errPrintDeclined           = errors.New("print declined")
	errConfirmationExpired     = errors.New("print confirmation expired")
	errConfirmationUnavailable = errors.New("print confirmation unavailable")
)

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
