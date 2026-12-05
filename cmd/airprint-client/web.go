package main

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"airprint-bridge/internal/pcprint"
)

//go:embed ui/*
var webAssets embed.FS

type queuedFile struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	Kind string `json:"kind"`
}

type webClient struct {
	initial []queuedFile
	files   map[int]printFile
	spool   string
	root    string
	exit    func()
	active  atomic.Int64
	upload  sync.Mutex
}

func startWebClient(args []string, onExit func()) (string, string, func(), error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", "", nil, err
	}
	root := filepath.Join(cache, "AirPrintBridge")
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", "", nil, err
	}
	spool, err := os.MkdirTemp(root, "client-session-")
	if err != nil {
		return "", "", nil, err
	}

	app := &webClient{spool: spool, root: root, files: make(map[int]printFile), exit: onExit}
	app.active.Store(time.Now().Unix())
	for i, path := range args {
		paths, err := prepare([]string{path})
		if err != nil {
			app.initial = append(app.initial, queuedFile{ID: i, Name: filepath.Base(path), Kind: "invalid"})
			continue
		}
		file := paths[0]
		app.files[i] = file
		app.initial = append(app.initial, queuedFile{i, filepath.Base(path), file.size, file.format})
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		_ = os.RemoveAll(spool)
		return "", "", nil, err
	}

	var secret [24]byte
	if _, err := rand.Read(secret[:]); err != nil {
		_ = listener.Close()
		_ = os.RemoveAll(spool)
		return "", "", nil, err
	}
	base := "/" + hex.EncodeToString(secret[:]) + "/"
	origin := "http://" + listener.Addr().String()
	server := &http.Server{
		Handler:           app.routes(listener.Addr().String(), origin, base),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       3 * time.Minute,
		WriteTimeout:      8 * time.Minute,
		IdleTimeout:       20 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	go server.Serve(listener)
	stop := func() {
		_ = server.Close()
		app.upload.Lock()
		app.upload.Unlock()
		_ = os.RemoveAll(spool)
	}

	if onExit != nil {
		go func() {
			timer := time.NewTicker(time.Minute)
			defer timer.Stop()
			for range timer.C {
				if time.Since(time.Unix(app.active.Load(), 0)) > 15*time.Minute && app.upload.TryLock() {
					app.upload.Unlock()
					onExit()
					return
				}
			}
		}()
	}
	return origin + base, root, stop, nil
}

func (a *webClient) routes(host, origin, base string) http.Handler {
	assets, _ := fs.Sub(webAssets, "ui")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' blob: data:; font-src 'self' blob:; worker-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		if r.Host != host || !strings.HasPrefix(r.URL.Path, base) ||
			(r.Method != http.MethodGet && (r.Method != http.MethodPost || r.Header.Get("Origin") != origin)) {
			http.NotFound(w, r)
			return
		}
		a.active.Store(time.Now().Unix())
		route := strings.TrimPrefix(r.URL.Path, base)
		switch {
		case r.Method == http.MethodGet && (route == "" || route == "app.css" || route == "app.js" || route == "layout.mjs" || strings.HasPrefix(route, "vendor/")):
			if route == "" {
				route = "index.html"
			}
			if strings.HasSuffix(route, ".mjs") {
				w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			}
			http.ServeFileFS(w, r, assets, route)
		case r.Method == http.MethodGet && route == "api/init":
			writeJSON(w, map[string]any{"address": loadAddress(a.root), "files": a.initial, "canExit": a.exit != nil})
		case r.Method == http.MethodPost && route == "api/exit" && a.exit != nil:
			w.WriteHeader(http.StatusNoContent)
			_ = http.NewResponseController(w).Flush()
			a.exit()

		case r.Method == http.MethodGet && route == "api/hosts":
			hosts, _ := discover(r.Context())
			result := make([]map[string]string, 0, len(hosts))
			for _, host := range hosts {
				result = append(result, map[string]string{"address": host.address, "label": host.label})
			}
			writeJSON(w, result)
		case r.Method == http.MethodGet && route == "api/preview":
			id, err := strconv.Atoi(r.URL.Query().Get("id"))
			file, ok := a.files[id]
			if err != nil || !ok || file.size > 16<<20 || pcprint.ImageSuffix(file.format) == "" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", file.format)
			http.ServeFile(w, r, file.path)
		case r.Method == http.MethodPost && route == "api/document":
			if !a.upload.TryLock() {
				http.Error(w, "Предыдущий файл ещё обрабатывается.", http.StatusConflict)
				return
			}
			defer a.upload.Unlock()
			file, cleanup, err := a.preparedFile(w, r)
			defer cleanup()
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", file.format)
			http.ServeFile(w, r, file.path)
		case r.Method == http.MethodPost && route == "api/host":
			address := r.URL.Query().Get("address")
			endpoint, err := hostURL(address)
			if err == nil {
				var info pcprint.Host
				info, err = checkHost(r.Context(), endpoint)
				if err == nil {
					saveAddress(a.root, address)
					writeJSON(w, info)
					return
				}
			}
			http.Error(w, err.Error(), http.StatusBadRequest)
		case r.Method == http.MethodPost && route == "api/send":
			if !a.upload.TryLock() {
				http.Error(w, "Предыдущий файл ещё отправляется.", http.StatusConflict)
				return
			}
			defer a.upload.Unlock()
			if err := a.send(w, r); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	})
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func (a *webClient) send(w http.ResponseWriter, r *http.Request) error {
	query := r.URL.Query()
	endpoint, err := hostURL(query.Get("address"))
	if err != nil {
		return err
	}
	file, cleanup, err := a.preparedFile(w, r)
	defer cleanup()
	if err != nil {
		return err
	}
	paper, copies := query.Get("paper"), query.Get("copies")
	if paper != "" || copies != "" {
		host, err := checkHost(r.Context(), endpoint)
		if err != nil {
			return err
		}
		if !slices.Contains(host.Papers, paper) {
			return errors.New("Формат бумаги недоступен. Проверьте выбранный принтер и версию хоста.")
		}
	}
	return sendPrintFile(r.Context(), endpoint, file, paper, copies)
}

func (a *webClient) preparedFile(w http.ResponseWriter, r *http.Request) (printFile, func(), error) {
	file, remove, err := a.readFile(w, r)
	if err != nil {
		return printFile{}, remove, err
	}
	converted, cleanup, err := convertDocument(r.Context(), file)
	return converted, func() {
		cleanup()
		remove()
	}, err
}

func (a *webClient) readFile(w http.ResponseWriter, r *http.Request) (printFile, func(), error) {
	query := r.URL.Query()
	noop := func() {}
	if idText := query.Get("id"); idText != "" {
		id, err := strconv.Atoi(idText)
		record, ok := a.files[id]
		if err != nil || !ok {
			return printFile{}, noop, errors.New("Файл недоступен.")
		}
		return record, noop, nil
	}
	name := query.Get("name")
	if name == "" || len(name) > 1024 || filepath.Base(name) != name || filepath.VolumeName(name) != "" ||
		strings.ContainsAny(name, ":\x00") || (pcprint.Format(name) == "" && !officeDocument(name)) {
		return printFile{}, noop, errors.New("Этот формат нужно сохранить в PDF перед отправкой.")
	}
	if r.ContentLength <= 0 || r.ContentLength > pcprint.MaxDocument {
		return printFile{}, noop, errors.New("Размер файла должен быть от 1 байта до 128 МБ.")
	}
	temp, err := os.CreateTemp(a.spool, "file-*"+strings.ToLower(filepath.Ext(name)))
	if err != nil {
		return printFile{}, noop, err
	}
	cleanup := func() { _ = os.Remove(temp.Name()) }
	size, err := io.Copy(temp, http.MaxBytesReader(w, r.Body, pcprint.MaxDocument))
	closeErr := temp.Close()
	if err != nil || closeErr != nil || size != r.ContentLength {
		return printFile{}, cleanup, errors.New("Не удалось прочитать файл полностью.")
	}
	return printFile{temp.Name(), pcprint.Format(name), size}, cleanup, nil
}
