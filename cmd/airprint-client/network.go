package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"airprint-bridge/internal/pcprint"

	"github.com/grandcat/zeroconf"
)

var httpClient = &http.Client{
	Transport: &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 4 * time.Second}).DialContext,
		ResponseHeaderTimeout: 3 * time.Minute,
	},
	Timeout:       5 * time.Minute,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type discoveredHost struct {
	address string
	label   string
}

func discover(ctx context.Context) ([]discoveredHost, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	resolver, err := zeroconf.NewResolver(zeroconf.SelectIPTraffic(zeroconf.IPv4))
	if err != nil {
		return nil, err
	}
	entries := make(chan *zeroconf.ServiceEntry, 16)
	if err := resolver.Browse(ctx, "_ipp._tcp", "local", entries); err != nil {
		return nil, err
	}
	var hosts []discoveredHost
	seen := make(map[string]bool)
	for entry := range entries {
		if entry.Port != pcprint.Port || !slices.Contains(entry.Text, pcprint.Discovery) {
			continue
		}
		for _, ip := range entry.AddrIPv4 {
			host := ip.String()
			if !seen[host] && pcprint.OnLink(ip) {
				seen[host] = true
				hosts = append(hosts, discoveredHost{host, entry.Instance + " · " + host})
			}
		}
	}
	slices.SortFunc(hosts, func(a, b discoveredHost) int { return strings.Compare(a.label, b.label) })
	return hosts, nil
}

func hostURL(address string) (string, error) {
	ip := net.ParseIP(strings.TrimSpace(address))
	if ip == nil || ip.To4() == nil || (!ip.IsGlobalUnicast() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast()) {
		return "", errors.New("Введите IPv4 хоста, например 192.168.1.25.")
	}
	if !pcprint.OnLink(ip) {
		return "", errors.New("IPv4 хоста должен быть в той же локальной подсети.")
	}
	return "http://" + net.JoinHostPort(ip.String(), strconv.Itoa(pcprint.Port)) + pcprint.Path, nil
}

func checkHost(ctx context.Context, endpoint string) (pcprint.Host, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return pcprint.Host{}, err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return pcprint.Host{}, errors.New("Хост недоступен. Проверьте его IP, подключение к сети и запуск AirPrint Bridge.")
	}
	defer resp.Body.Close()
	var info pcprint.Host
	if resp.StatusCode != http.StatusOK ||
		json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&info) != nil ||
		info.Version != pcprint.Version {
		return pcprint.Host{}, errors.New("По этому адресу нет совместимого хоста AirPrint Bridge.")
	}
	if !info.Enabled {
		return info, errors.New("В трее хоста включите «Разрешить задания от ПК в локальной сети».")
	}
	if info.Printer == "" {
		return info, errors.New("На хосте ещё не выбран принтер.")
	}
	return info, nil
}

type printFile struct {
	path   string
	format string
	size   int64
}

func prepare(paths []string) ([]printFile, error) {
	files := make([]printFile, 0, len(paths))
	for _, path := range paths {
		name := filepath.Base(path)
		format := pcprint.Format(path)
		if format == "" && !officeDocument(path) {
			return nil, fmt.Errorf("%s: сохраните файл в PDF и отправьте его.", name)
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s: файл недоступен.", name)
		}
		if info.Size() < 1 || info.Size() > pcprint.MaxDocument {
			return nil, fmt.Errorf("%s: размер должен быть от 1 байта до 128 МБ.", name)
		}
		files = append(files, printFile{path, format, info.Size()})
	}
	return files, nil
}

func sendFile(ctx context.Context, endpoint string, file printFile) error {
	return sendPrintFile(ctx, endpoint, file, "", "")
}

func sendPrintFile(ctx context.Context, endpoint string, file printFile, paper, copies string) error {
	f, err := os.Open(file.path)
	if err != nil {
		return errors.New("Файл недоступен.")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() != file.size || !info.Mode().IsRegular() {
		return errors.New("Файл изменился. Выберите его заново.")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, f)
	if err != nil {
		return err
	}
	req.ContentLength = file.size
	req.Header.Set("Content-Type", file.format)
	req.Header.Set(pcprint.Header, pcprint.Version)
	if paper != "" || copies != "" {
		req.Header.Set(pcprint.PaperHeader, paper)
		req.Header.Set(pcprint.CopiesHeader, copies)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return errors.New("Связь прервалась. Проверьте очередь на хосте перед повторной отправкой.")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	switch strings.TrimSpace(string(body)) {
	case "unsupported-layout":
		return errors.New("Хост или выбранный принтер не поддерживает эти параметры печати.")
	case "client-printing-disabled":
		return errors.New("Хост отключил задания от ПК.")
	case "no-printer":
		return errors.New("На хосте не выбран принтер.")
	case "printer-busy":
		return errors.New("Хост уже обрабатывает задание. Попробуйте чуть позже.")
	case "invalid-image":
		return errors.New("Хост отклонил повреждённое или слишком большое изображение.")
	case "print-declined":
		return errors.New("На хосте отклонили печать.")
	case "confirmation-expired":
		return errors.New("Время ожидания подтверждения на хосте истекло.")
	case "confirmation-unavailable":
		return errors.New("Хост не смог показать окно подтверждения.")
	case "print-failed":
		return errors.New("Хост не смог передать задание в очередь Windows. Проверьте журнал в трее хоста.")
	default:
		return fmt.Errorf("Хост отклонил задание (HTTP %d).", resp.StatusCode)
	}
}
