package main

import (
	"airprint-bridge/internal/pcprint"
	"bufio"
	"context"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/OpenPrinting/goipp"
	"github.com/grandcat/zeroconf"
)

const (
	port        = pcprint.Port
	queuePath   = "/ipp/print"
	pdf         = "application/pdf"
	urf         = "image/urf"
	maxDocument = pcprint.MaxDocument
	mediaA4     = "iso_a4_210x297mm"
	mediaLetter = "na_letter_8.5x11in"
)

var operations = []goipp.Op{
	goipp.OpPrintJob, goipp.OpValidateJob, goipp.OpGetPrinterAttributes,
	goipp.OpGetJobAttributes, goipp.OpGetJobs,
}

type printer struct {
	name   string
	color  bool
	papers []string
}

type options struct {
	beforePrint func(context.Context) error
	copies      int
	paper       string
	mono        bool
	layout      bool
}

type bridge struct {
	selected     atomic.Pointer[printer]
	pcEnabled    atomic.Bool
	pcConfirm    atomic.Bool
	confirmPrint func(context.Context, string, string, int64) error
	busy         chan struct{}
	print        func(context.Context, printer, io.Reader, string, options) error
	mu           sync.Mutex
	next         int
	jobs         map[int]goipp.Attributes
}

func launchBridge(b *bridge) (*http.Server, error) {
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return nil, err
	}
	server := &http.Server{
		Handler: b, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 3 * time.Minute, WriteTimeout: 5 * time.Minute,
		IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10,
	}
	go func() {
		if err := server.Serve(listener); err != http.ErrServerClosed {
			log.Print(err)
		}
	}()
	return server, nil
}

func advertise(p printer) (*zeroconf.Server, error) {
	name := strings.NewReplacer(".", " ", "\\", " ").Replace(p.name)
	for len(name) > 52 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	profile, color := "W8,RS300", "F"
	if p.color {
		profile, color = "W8,SRGB24,RS300", "T"
	}
	return zeroconf.Register(name+" (AirPrint)", "_ipp._tcp,_universal", "local", port, []string{
		pcprint.Discovery, "txtvers=1", "qtotal=1", "rp=ipp/print", "ty=" + name,
		"pdl=" + pdf + "," + urf, "URF=" + profile,
		"Color=" + color, "Duplex=F", "Transparent=T", "Binary=T",
	}, nil)
}

func attr(name string, tag goipp.Tag, val goipp.Value, rest ...goipp.Value) goipp.Attribute {
	return goipp.MakeAttr(name, tag, val, rest...)
}

func str(name string, tag goipp.Tag, values ...string) goipp.Attribute {
	a := attr(name, tag, goipp.String(values[0]))
	for _, v := range values[1:] {
		a.Values.Add(tag, goipp.String(v))
	}
	return a
}

func values(name string, groups ...goipp.Attributes) []string {
	for _, group := range groups {
		for _, a := range group {
			if a.Name == name {
				out := make([]string, 0, len(a.Values))
				for _, v := range a.Values {
					out = append(out, v.V.String())
				}
				return out
			}
		}
	}
	return nil
}

func first(name string, groups ...goipp.Attributes) string {
	for _, v := range values(name, groups...) {
		return v
	}
	return ""
}

func mediaSize(x, y int) goipp.Collection {
	return goipp.Collection{
		attr("x-dimension", goipp.TagInteger, goipp.Integer(x)),
		attr("y-dimension", goipp.TagInteger, goipp.Integer(y)),
	}
}

func mediaCollection(name string, x, y int) goipp.Collection {
	return goipp.Collection{
		attr("media-size", goipp.TagBeginCollection, mediaSize(x, y)),
		str("media-size-name", goipp.TagKeyword, name),
	}
}

func readMedia(attrs goipp.Attributes) string {
	for _, a := range attrs {
		if a.Name != "media-col" || len(a.Values) == 0 {
			continue
		}
		col, ok := a.Values[0].V.(goipp.Collection)
		if !ok {
			return "invalid"
		}
		if name := first("media-size-name", goipp.Attributes(col)); name != "" {
			return name
		}
		for _, member := range col {
			if member.Name != "media-size" || len(member.Values) == 0 {
				continue
			}
			dim, ok := member.Values[0].V.(goipp.Collection)
			if !ok {
				return "invalid"
			}
			x := first("x-dimension", goipp.Attributes(dim))
			y := first("y-dimension", goipp.Attributes(dim))
			switch {
			case x == "21000" && y == "29700":
				return mediaA4
			case x == "21590" && y == "27940":
				return mediaLetter
			default:
				return "invalid"
			}
		}
	}
	return first("media", attrs)
}

func printerAttributes(p printer, uri string, busy bool) goipp.Attributes {
	s := str
	a := attr
	state, queued := goipp.Integer(3), goipp.Integer(0)
	if busy {
		state, queued = 4, 1
	}
	ops := a("operations-supported", goipp.TagEnum, goipp.Integer(operations[0]))
	for _, op := range operations[1:] {
		ops.Values.Add(goipp.TagEnum, goipp.Integer(op))
	}
	color := s("print-color-mode-supported", goipp.TagKeyword, "monochrome")
	raster := s("urf-supported", goipp.TagKeyword, "W8", "RS300")
	mode := "monochrome"
	if p.color {
		color.Values.Add(goipp.TagKeyword, goipp.String("color"))
		raster.Values.Add(goipp.TagKeyword, goipp.String("SRGB24"))
		mode = "color"
	}
	return goipp.Attributes{
		s("printer-uri-supported", goipp.TagURI, uri),
		s("uri-authentication-supported", goipp.TagKeyword, "none"),
		s("uri-security-supported", goipp.TagKeyword, "none"),
		s("printer-name", goipp.TagName, p.name),
		s("printer-info", goipp.TagText, p.name),
		s("printer-make-and-model", goipp.TagText, p.name),
		a("printer-state", goipp.TagEnum, state),
		s("printer-state-reasons", goipp.TagKeyword, "none"),
		a("printer-is-accepting-jobs", goipp.TagBoolean, goipp.Boolean(true)),
		a("queued-job-count", goipp.TagInteger, queued),
		s("ipp-versions-supported", goipp.TagKeyword, "1.1", "2.0"),
		ops,
		s("charset-configured", goipp.TagCharset, "utf-8"),
		s("charset-supported", goipp.TagCharset, "utf-8"),
		s("natural-language-configured", goipp.TagLanguage, "en"),
		s("generated-natural-language-supported", goipp.TagLanguage, "en"),
		s("document-format-default", goipp.TagMimeType, pdf),
		s("document-format-supported", goipp.TagMimeType, pdf, urf),
		s("compression-supported", goipp.TagKeyword, "none"),
		a("multiple-document-jobs-supported", goipp.TagBoolean, goipp.Boolean(false)),
		a("color-supported", goipp.TagBoolean, goipp.Boolean(p.color)),
		color, raster,
		s("print-color-mode-default", goipp.TagKeyword, mode),
		s("media-default", goipp.TagKeyword, mediaA4),
		s("media-supported", goipp.TagKeyword, mediaA4, mediaLetter),
		s("media-ready", goipp.TagKeyword, mediaA4),
		s("media-col-supported", goipp.TagKeyword, "media-size", "media-size-name"),
		a("media-col-default", goipp.TagBeginCollection, mediaCollection(mediaA4, 21000, 29700)),
		a("media-col-ready", goipp.TagBeginCollection, mediaCollection(mediaA4, 21000, 29700)),
		a("media-col-database", goipp.TagBeginCollection, mediaCollection(mediaA4, 21000, 29700), mediaCollection(mediaLetter, 21590, 27940)),
		a("media-size-supported", goipp.TagBeginCollection, mediaSize(21000, 29700), mediaSize(21590, 27940)),
		a("page-ranges-supported", goipp.TagBoolean, goipp.Boolean(false)),
		s("sides-default", goipp.TagKeyword, "one-sided"),
		s("sides-supported", goipp.TagKeyword, "one-sided"),
		a("copies-default", goipp.TagInteger, goipp.Integer(1)),
		a("copies-supported", goipp.TagRange, goipp.Range{Lower: 1, Upper: 99}),
		a("printer-resolution-default", goipp.TagResolution, goipp.Resolution{Xres: 300, Yres: 300, Units: 3}),
		a("printer-resolution-supported", goipp.TagResolution, goipp.Resolution{Xres: 300, Yres: 300, Units: 3}),
		s("job-creation-attributes-supported", goipp.TagKeyword, "copies", "media", "media-col", "sides", "print-color-mode"),
	}
}

func filter(attrs goipp.Attributes, requested []string) goipp.Attributes {
	if len(requested) == 0 {
		return attrs
	}
	wanted := make(map[string]bool, len(requested))
	for _, name := range requested {
		if name == "all" {
			return attrs
		}
		wanted[name] = true
	}
	var out goipp.Attributes
	for _, a := range attrs {
		if wanted[a.Name] {
			out = append(out, a)
		}
	}
	return out
}

func (b *bridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == pcprint.Path {
		b.servePCPrint(w, r)
		return
	}
	jobPath := strings.TrimPrefix(r.URL.Path, queuePath+"/jobs/")
	jobID, _ := strconv.Atoi(jobPath)
	if r.URL.Path != queuePath && jobID <= 0 {
		http.NotFound(w, r)
		return
	}
	mimeType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if r.Method != http.MethodPost || mimeType != "application/ipp" {
		http.Error(w, "Expected an IPP POST", http.StatusBadRequest)
		return
	}
	body := bufio.NewReader(http.MaxBytesReader(w, r.Body, maxDocument+(32<<10)))
	var req goipp.Message
	if err := req.Decode(&io.LimitedReader{R: body, N: 32 << 10}); err != nil {
		http.Error(w, "Invalid IPP request", http.StatusBadRequest)
		return
	}
	resp := goipp.NewResponse(req.Version, goipp.StatusOk, req.RequestID)
	resp.Operation = goipp.Attributes{
		str("attributes-charset", goipp.TagCharset, "utf-8"),
		str("attributes-natural-language", goipp.TagLanguage, "en"),
	}
	p := b.selected.Load()
	uri := (&url.URL{Scheme: "ipp", Host: r.Host, Path: queuePath}).String()
	requested := values("requested-attributes", req.Operation)
	switch {
	case req.Version != goipp.MakeVersion(1, 1) && req.Version != goipp.MakeVersion(2, 0):
		resp.Code = goipp.Code(goipp.StatusErrorVersionNotSupported)
		resp.Version = goipp.MakeVersion(2, 0)
	case jobID > 0 && goipp.Op(req.Code) != goipp.OpGetJobAttributes:
		resp.Code = goipp.Code(goipp.StatusErrorOperationNotSupported)
	case p == nil:
		resp.Code = goipp.Code(goipp.StatusErrorNotAcceptingJobs)
	default:
		switch goipp.Op(req.Code) {
		case goipp.OpGetPrinterAttributes:
			resp.Printer = filter(printerAttributes(*p, uri, len(b.busy) > 0), requested)
		case goipp.OpGetJobs:
			// Completed jobs are available individually by job ID.
		case goipp.OpGetJobAttributes:
			id, _ := strconv.Atoi(first("job-id", req.Operation))
			if id == 0 {
				u, _ := url.Parse(first("job-uri", req.Operation))
				if u != nil {
					id, _ = strconv.Atoi(strings.TrimPrefix(u.Path, queuePath+"/jobs/"))
				}
			}
			if id == 0 {
				id = jobID
			}
			b.mu.Lock()
			job := b.jobs[id]
			b.mu.Unlock()
			if job == nil {
				resp.Code = goipp.Code(goipp.StatusErrorNotFound)
			} else {
				resp.Job = filter(job, requested)
			}
		case goipp.OpPrintJob, goipp.OpValidateJob:
			b.process(r.Context(), resp, &req, body, *p, uri)
		default:
			resp.Code = goipp.Code(goipp.StatusErrorOperationNotSupported)
		}
	}
	w.Header().Set("Content-Type", "application/ipp")
	if err := resp.Encode(w); err != nil {
		log.Print(err)
	}
}

func (b *bridge) process(ctx context.Context, resp, req *goipp.Message, body *bufio.Reader, p printer, uri string) {
	format := first("document-format", req.Operation)
	if format == "" || format == "application/octet-stream" {
		format = pdf
		if goipp.Op(req.Code) == goipp.OpPrintJob {
			if magic, _ := body.Peek(7); string(magic) == "UNIRAST" {
				format = urf
			}
		}
	}
	if format != pdf && format != urf {
		resp.Code = goipp.Code(goipp.StatusErrorDocumentFormatNotSupported)
		return
	}
	if compression := first("compression", req.Operation); compression != "" && compression != "none" {
		resp.Code = goipp.Code(goipp.StatusErrorCompressionNotSupported)
		return
	}
	opts := options{copies: 1, paper: "A4", mono: !p.color}
	copies := first("copies", req.Job)
	if copies != "" {
		opts.copies, _ = strconv.Atoi(copies)
	}
	media := readMedia(req.Job)
	if media == mediaLetter {
		opts.paper = "letter"
	}
	sides := first("sides", req.Job)
	color := first("print-color-mode", req.Job)
	opts.mono = opts.mono || color == "monochrome"
	if opts.copies < 1 || opts.copies > 99 ||
		(media != "" && media != mediaA4 && media != mediaLetter) ||
		(sides != "" && sides != "one-sided") ||
		(color != "" && color != "auto" && color != "monochrome" && (color != "color" || !p.color)) {
		resp.Code = goipp.Code(goipp.StatusErrorAttributesOrValues)
		return
	}
	if goipp.Op(req.Code) == goipp.OpValidateJob {
		return
	}
	select {
	case b.busy <- struct{}{}:
		defer func() { <-b.busy }()
	default:
		resp.Code = goipp.Code(goipp.StatusErrorBusy)
		return
	}

	if err := b.print(ctx, p, body, format, opts); err != nil {
		log.Printf("Print failed: %v", err)
		resp.Code = goipp.Code(goipp.StatusErrorInternal)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.next++
	id := b.next
	if id > 100 {
		delete(b.jobs, id-100)
	}
	jobURL, err := url.Parse(uri)
	if err != nil {
		jobURL = &url.URL{Path: queuePath}
	}
	jobURL.Path = fmt.Sprintf("%s/jobs/%d", queuePath, id)
	job := goipp.Attributes{
		str("job-uri", goipp.TagURI, jobURL.String()),
		attr("job-id", goipp.TagInteger, goipp.Integer(id)),
		attr("job-state", goipp.TagEnum, goipp.Integer(9)),
		str("job-state-reasons", goipp.TagKeyword, "job-completed-successfully"),
	}
	b.jobs[id] = job
	resp.Job = job
}
