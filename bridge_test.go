package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/OpenPrinting/goipp"
)

func TestPrintJobRoutesDocumentAndReturnsJob(t *testing.T) {
	const doc = "%PDF-1.4\ntest"
	called := false
	b := &bridge{
		busy: make(chan struct{}, 1),
		jobs: make(map[int]goipp.Attributes),
		print: func(_ context.Context, p printer, r io.Reader, format string, opts options) error {
			called = true
			data, err := io.ReadAll(r)
			if err != nil {
				return err
			}
			if p.name != "USB Printer" || format != pdf || string(data) != doc ||
				opts.copies != 2 || opts.paper != "letter" || !opts.mono {
				t.Fatalf("document routed incorrectly: %v, %s, %+v, %q", p, format, opts, data)
			}
			return nil
		},
	}
	b.selected.Store(&printer{name: "USB Printer", color: true})
	request := func(op goipp.Op, path string, attrs, job goipp.Attributes, data string) goipp.Message {
		t.Helper()
		req := goipp.NewRequest(goipp.MakeVersion(2, 0), op, 1)
		req.Operation = append(goipp.Attributes{
			str("attributes-charset", goipp.TagCharset, "utf-8"),
			str("attributes-natural-language", goipp.TagLanguage, "en"),
		}, attrs...)
		req.Job = job
		var wire bytes.Buffer
		if err := req.Encode(&wire); err != nil {
			t.Fatal(err)
		}
		wire.WriteString(data)
		post := httptest.NewRequest(http.MethodPost, "http://printer.local:8631"+path, &wire)
		post.Header.Set("Content-Type", "application/ipp")
		rec := httptest.NewRecorder()
		b.ServeHTTP(rec, post)
		if rec.Code != http.StatusOK {
			t.Fatalf("HTTP status %d: %s", rec.Code, rec.Body)
		}
		var resp goipp.Message
		if err := resp.Decode(rec.Body); err != nil {
			t.Fatal(err)
		}
		if resp.Code != goipp.Code(goipp.StatusOk) {
			t.Fatalf("IPP status %s", goipp.Status(resp.Code))
		}
		return resp
	}

	info := request(goipp.OpGetPrinterAttributes, queuePath,
		goipp.Attributes{str("requested-attributes", goipp.TagKeyword, "document-format-supported", "media-col-database")}, nil, "")
	if len(info.Printer) != 2 || len(values("document-format-supported", info.Printer)) != 2 {
		t.Fatalf("unexpected printer attributes %v", info.Printer)
	}
	job := request(goipp.OpPrintJob, queuePath, nil, goipp.Attributes{
		attr("copies", goipp.TagInteger, goipp.Integer(2)),
		attr("media-col", goipp.TagBeginCollection, mediaCollection(mediaLetter, 21590, 27940)),
		str("print-color-mode", goipp.TagKeyword, "monochrome"),
	}, doc)
	if !called || first("job-id", job.Job) != "1" {
		t.Fatalf("missing print job: %v", job.Job)
	}
	status := request(goipp.OpGetJobAttributes, queuePath+"/jobs/1", nil, nil, "")
	if first("job-state", status.Job) != "9" {
		t.Fatalf("unexpected job state: %v", status.Job)
	}
}

func TestAppleRasterStreamsTwoPages(t *testing.T) {
	body := append([]byte("UNIRAST\x00"), 0, 0, 0, 2)
	header := make([]byte, 32)
	header[0] = 8
	binary.BigEndian.PutUint32(header[12:], 300)
	binary.BigEndian.PutUint32(header[16:], 300)
	binary.BigEndian.PutUint32(header[20:], 300)
	for range 2 {
		body = append(body, header...)
		body = append(body, 255, 128, 43, 128) // 256 white lines, then 44.
	}
	out, err := os.Create(filepath.Join(t.TempDir(), "print.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if err := writeDocument(out, bytes.NewReader(body), urf); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(out.Name())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, []byte("%PDF-1.4")) ||
		bytes.Count(raw, []byte("/MediaBox [0 0 72.0000 72.0000]")) != 2 ||
		!strings.HasSuffix(string(raw), "%%EOF\n") {
		t.Fatal("incorrect PDF structure")
	}
	if err := writeDocument(out, bytes.NewReader(body[:len(body)-1]), urf); err == nil {
		t.Fatal("accepted truncated Apple Raster document")
	}
}
