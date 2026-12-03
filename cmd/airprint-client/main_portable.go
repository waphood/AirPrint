//go:build darwin || linux

package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
)

func main() {
	if err := runPortable(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runPortable() error {
	done := make(chan struct{})
	var once sync.Once
	exit := func() { once.Do(func() { close(done) }) }
	address, _, stop, err := startWebClient(os.Args[1:], exit)
	if err != nil {
		return err
	}
	defer stop()

	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "/usr/bin/open"
	}
	command := exec.Command(opener, address)
	if err := command.Start(); err != nil {
		return fmt.Errorf("не удалось открыть браузер: %w", err)
	}
	opened := make(chan error, 1)
	go func() { opened <- command.Wait() }()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	for {
		select {
		case err := <-opened:
			if err != nil {
				return fmt.Errorf("не удалось открыть браузер: %w", err)
			}
			opened = nil
		case <-signals:
			return nil
		case <-done:
			return nil
		}
	}
}

func loadAddress(root string) string {
	data, _ := os.ReadFile(filepath.Join(root, "client-host"))
	return strings.TrimSpace(string(data))
}

func saveAddress(root, address string) {
	_ = os.WriteFile(filepath.Join(root, "client-host"), []byte(strings.TrimSpace(address)), 0600)
}

func hideConsole(_ *exec.Cmd) {}
