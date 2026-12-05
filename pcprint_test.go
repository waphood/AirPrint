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

func TestPCPrintConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name        string
		enabled     bool
		decision    error
		status      int
		shouldPrint bool
	}{
		{"disabled", false, errPrintDeclined, http.StatusNoContent, true},
		{"approved", true, nil, http.StatusNoContent, true},
		{"declined", true, errPrintDeclined, http.StatusForbidden, false},
		{"timed out", true, errConfirmationExpired, http.StatusRequestTimeout, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prompts, prints := 0, 0
			b := &bridge{busy: make(chan struct{}, 1)}
			b.selected.Store(&printer{name: "Printer"})
			b.pcEnabled.Store(true)
			b.pcConfirm.Store(tc.enabled)
			b.confirmPrint = func(context.Context, string, string, int64) error {
				prompts++
				return tc.decision
			}
			b.print = func(ctx context.Context, _ printer, body io.Reader, _ string, opts options) error {
				if _, err := io.Copy(io.Discard, body); err != nil {
					return err
				}
				if err := opts.beforePrint(ctx); err != nil {
					return err
				}
				prints++
				return nil
			}
			req := httptest.NewRequest(http.MethodPost, pcprint.Path, strings.NewReader("%PDF-1.4"))
			req.RemoteAddr = "127.0.0.1:8080"
			req.Header.Set(pcprint.Header, pcprint.Version)
			req.Header.Set("Content-Type", pcprint.PDF)
			rec := httptest.NewRecorder()
			b.ServeHTTP(rec, req)
			if rec.Code != tc.status || (prompts == 1) != tc.enabled || (prints == 1) != tc.shouldPrint {
				t.Fatalf("status=%d, prompts=%d, jobs=%d", rec.Code, prompts, prints)
			}
		})
	}
}

func TestPCPrintPreparedLayout(t *testing.T) {
	b := &bridge{busy: make(chan struct{}, 1)}
	b.selected.Store(&printer{papers: []string{"A4", "A5"}})
	b.pcEnabled.Store(true)
	jobs := 0
	b.print = func(_ context.Context, _ printer, _ io.Reader, _ string, opts options) error {
		jobs++
		if got := printSettings(opts); got != "noscale,2x,paper=A5,simplex,monochrome" {
			t.Errorf("unexpected print settings: %q", got)
		}
		return nil
	}
	for _, tc := range []struct {
		paper  string
		copies string
		want   int
	}{
		{"A3", "2", http.StatusBadRequest},
		{"A5", "", http.StatusBadRequest},
		{"A5", "100", http.StatusBadRequest},
		{"A5", "2", http.StatusNoContent},
	} {
		req := httptest.NewRequest(http.MethodPost, pcprint.Path, strings.NewReader("%PDF-1.4"))
		req.RemoteAddr = "127.0.0.1:8080"
		req.Header.Set(pcprint.Header, pcprint.Version)
		req.Header.Set("Content-Type", pcprint.PDF)
		req.Header.Set(pcprint.PaperHeader, tc.paper)
		req.Header.Set(pcprint.CopiesHeader, tc.copies)
		rec := httptest.NewRecorder()
		b.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s × %s returned %d, want %d", tc.paper, tc.copies, rec.Code, tc.want)
		}
	}
	if jobs != 1 {
		t.Errorf("accepted %d jobs, want 1", jobs)
	}
}
