package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	webview2 "github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/webviewloader"
	"golang.org/x/sys/windows/registry"
)

func openWebClient(args []string) (bool, error) {
	if version, err := webviewloader.GetInstalledVersion(); err != nil || version == "" {
		return false, nil
	}
	address, root, stop, err := startWebClient(args, nil)
	if err != nil {
		return true, err
	}
	defer stop()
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
	window.Navigate(address)
	window.Run()
	return true, nil
}

func loadAddress(_ string) string {
	if key, err := registry.OpenKey(registry.CURRENT_USER, clientSettings, registry.QUERY_VALUE); err == nil {
		defer key.Close()
		address, _, _ := key.GetStringValue("Host")
		return address
	}
	return ""
}

func saveAddress(_, address string) {
	if key, _, err := registry.CreateKey(registry.CURRENT_USER, clientSettings, registry.SET_VALUE); err == nil {
		defer key.Close()
		_ = key.SetStringValue("Host", strings.TrimSpace(address))
	}
}

func hideConsole(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
