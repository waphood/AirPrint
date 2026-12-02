package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"airprint-bridge/internal/pcprint"
)

func TestPCPrintHostSwitchAndSharedQueue(t *testing.T) {
	const document = "%PDF-1.4"
	printed := 0
	b := &bridge{
		busy: make(chan struct{}, 1),
		print: func(_ context.Context, p printer, body io.Reader, format string, opts options) error {
			printed++
			got, err := io.ReadAll(body)
			if err != nil || string(got) != document || p.name != "USB Printer" ||
				format != pcprint.PDF || opts.copies != 1 || opts.paper != "A4" {
				t.Fatalf("unexpected print job: %v %q %q %+v %v", p, got, format, opts, err)
			}
			return nil
		},
	}
	b.selected.Store(&printer{name: "USB Printer"})
	request := func(remote, version, format string) int {
		req := httptest.NewRequest(http.MethodPost, pcprint.Path, strings.NewReader(document))
		req.RemoteAddr = remote
		req.Header.Set(pcprint.Header, version)
		req.Header.Set("Content-Type", format)
		res := httptest.NewRecorder()
		b.ServeHTTP(res, req)
		return res.Code
	}

	const local = "127.0.0.1:8080"
	if got := request(local, pcprint.Version, pcprint.PDF); got != http.StatusForbidden {
		t.Fatalf("disabled host returned %d", got)
	}
	b.pcEnabled.Store(true)
	if got := request("203.0.113.42:8080", pcprint.Version, pcprint.PDF); got != http.StatusForbidden {
		t.Fatalf("off-subnet client returned %d", got)
	}
	if got := request(local, "", pcprint.PDF); got != http.StatusForbidden {
		t.Fatalf("missing client header returned %d", got)
	}
	if got := request(local, pcprint.Version, "text/plain"); got != http.StatusUnsupportedMediaType {
		t.Fatalf("unsupported format returned %d", got)
	}
	b.busy <- struct{}{}
	if got := request(local, pcprint.Version, pcprint.PDF); got != http.StatusConflict {
		t.Fatalf("busy host returned %d", got)
	}
	<-b.busy
	if got := request(local, pcprint.Version, pcprint.PDF); got != http.StatusNoContent || printed != 1 {
		t.Fatalf("expected one successful submission, status %d, jobs %d", got, printed)
	}
}
