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
	"strconv"
	"strings"
	"sync"
	"time"

	"airprint-bridge/internal/pcprint"

	webview2 "github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/webviewloader"
	"golang.org/x/sys/windows/registry"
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
	upload  sync.Mutex
}

func openWebClient(args []string) (bool, error) {
	if version, err := webviewloader.GetInstalledVersion(); err != nil || version == "" {
		return false, nil
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return true, err
	}
	root := filepath.Join(cache, "AirPrintBridge")
	if err := os.MkdirAll(root, 0700); err != nil {
		return true, err
	}
	spool, err := os.MkdirTemp(root, "client-session-")
	if err != nil {
		return true, err
	}
	defer os.RemoveAll(spool)

	app := &webClient{spool: spool, files: make(map[int]printFile)}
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
		return true, err
	}
	defer listener.Close()
	var secret [24]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return true, err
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
	defer func() {
		_ = server.Close()
		app.upload.Lock()
		app.upload.Unlock()
	}()

	window := webview2.NewWithOptions(webview2.WebViewOptions{
		DataPath:      filepath.Join(root, "webview"),
		AutoFocus:     true,
		WindowOptions: webview2.WindowOptions{Title: "AirPrint Bridge", Width: 526, Height: 568, Center: true},
	})
	if window == nil {
		return false, nil
	}
	defer window.Destroy()
	window.SetSize(510, 530, webview2.HintFixed)
	window.Navigate(origin + base)
	window.Run()
	return true, nil
}

func (a *webClient) routes(host, origin, base string) http.Handler {
	assets, _ := fs.Sub(webAssets, "ui")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' blob:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		if r.Host != host || !strings.HasPrefix(r.URL.Path, base) ||
			(r.Method != http.MethodGet && (r.Method != http.MethodPost || r.Header.Get("Origin") != origin)) {
			http.NotFound(w, r)
			return
		}
		route := strings.TrimPrefix(r.URL.Path, base)
		switch {
		case r.Method == http.MethodGet && (route == "" || route == "app.css" || route == "app.js"):
			if route == "" {
				route = "index.html"
			}
			http.ServeFileFS(w, r, assets, route)
		case r.Method == http.MethodGet && route == "api/init":
			address := ""
			if key, err := registry.OpenKey(registry.CURRENT_USER, clientSettings, registry.QUERY_VALUE); err == nil {
				address, _, _ = key.GetStringValue("Host")
				_ = key.Close()
			}
			writeJSON(w, map[string]any{"address": address, "files": a.initial})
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
		case r.Method == http.MethodPost && route == "api/host":
			address := r.URL.Query().Get("address")
			endpoint, err := hostURL(address)
			if err == nil {
				var info pcprint.Host
				info, err = checkHost(r.Context(), endpoint)
				if err == nil {
					if key, _, e := registry.CreateKey(registry.CURRENT_USER, clientSettings, registry.SET_VALUE); e == nil {
						_ = key.SetStringValue("Host", strings.TrimSpace(address))
						_ = key.Close()
					}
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
	var file printFile
	if idText := query.Get("id"); idText != "" {
		id, err := strconv.Atoi(idText)
		record, ok := a.files[id]
		if err != nil || !ok {
			return errors.New("Файл недоступен.")
		}
		file = record
	} else {
		name := query.Get("name")
		if name == "" || len(name) > 1024 || filepath.Base(name) != name || filepath.VolumeName(name) != "" ||
			strings.ContainsAny(name, ":\x00") || (pcprint.Format(name) == "" && !officeDocument(name)) {
			return errors.New("Этот формат нужно сохранить в PDF перед отправкой.")
		}
		if r.ContentLength <= 0 || r.ContentLength > pcprint.MaxDocument {
			return errors.New("Размер файла должен быть от 1 байта до 128 МБ.")
		}
		temp, err := os.CreateTemp(a.spool, "file-*"+strings.ToLower(filepath.Ext(name)))
		if err != nil {
			return err
		}
		defer os.Remove(temp.Name())
		size, err := io.Copy(temp, http.MaxBytesReader(w, r.Body, pcprint.MaxDocument))
		closeErr := temp.Close()
		if err != nil || closeErr != nil || size != r.ContentLength {
			return errors.New("Не удалось прочитать файл полностью.")
		}
		file = printFile{temp.Name(), pcprint.Format(name), size}
	}
	converted, cleanup, err := convertDocument(r.Context(), file)
	defer cleanup()
	if err != nil {
		return err
	}
	return sendFile(r.Context(), endpoint, converted)
}
