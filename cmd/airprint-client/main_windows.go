package main

//go:generate go run github.com/akavel/rsrc@v0.10.2 -arch amd64 -manifest client.manifest -ico ../../tray.ico -o client_windows_amd64.syso

import (
	"airprint-bridge/internal/pcprint"
	"context"
	"fmt"
	"golang.org/x/sys/windows/registry"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"
	"github.com/lxn/win"
)

type clientWindow struct {
	window                                      *walk.MainWindow
	hostList                                    *walk.ComboBox
	address                                     *walk.LineEdit
	refresh, choose                             *walk.PushButton
	status                                      *walk.Label
	art                                         *walk.CustomWidget
	hosts                                       []discoveredHost
	searching, sending                          bool
	pending                                     []string
	started                                     time.Time
	canvasBackground, track, accent, paper, ink *walk.SolidColorBrush
	ctx                                         context.Context
	closed                                      atomic.Bool
}

func main() {
	runtime.LockOSThread()
	if exe, err := os.Executable(); err == nil {
		if _, err := os.Stat(filepath.Join(filepath.Dir(exe), pcprint.UpdateRequest)); err == nil {
			walk.MsgBox(nil, "AirPrint Bridge", "Устанавливается обновление. Откройте клиент через минуту.", walk.MsgBoxIconInformation)
			return
		}
	}
	usedWeb, err := openWebClient(os.Args[1:])
	if !usedWeb && err == nil {
		err = openClient(os.Args[1:])
	}
	if err != nil {
		walk.MsgBox(nil, "AirPrint Bridge", err.Error(), walk.MsgBoxIconError)
	}
}

func openClient(paths []string) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &clientWindow{ctx: ctx, pending: paths}
	defer c.closed.Store(true)
	for _, brush := range []struct {
		target **walk.SolidColorBrush
		color  walk.Color
	}{
		{&c.canvasBackground, walk.RGB(237, 245, 255)},
		{&c.track, walk.RGB(170, 197, 231)},
		{&c.accent, walk.RGB(29, 98, 183)},
		{&c.paper, walk.RGB(255, 255, 255)},
		{&c.ink, walk.RGB(39, 67, 102)},
	} {
		resource, err := walk.NewSolidColorBrush(brush.color)
		if err != nil {
			return err
		}
		*brush.target = resource
		defer resource.Dispose()
	}

	err := (MainWindow{
		AssignTo:    &c.window,
		Title:       "AirPrint Bridge",
		Size:        Size{Width: 510, Height: 410},
		MinSize:     Size{Width: 510, Height: 410},
		Font:        Font{Family: "Segoe UI", PointSize: 10},
		Layout:      VBox{Margins: Margins{Left: 24, Top: 20, Right: 24, Bottom: 20}, Spacing: 10},
		OnDropFiles: c.acceptFiles,
		Children: []Widget{
			Label{
				Text: "Печать на другом ПК",
				Font: Font{Family: "Segoe UI", PointSize: 20, Bold: true},
			},
			Label{Text: "Выберите хост или введите его IP-адрес."},
			Composite{
				Layout: HBox{MarginsZero: true, Spacing: 8},
				Children: []Widget{
					ComboBox{AssignTo: &c.hostList, StretchFactor: 1, OnCurrentIndexChanged: c.selectHost},
					PushButton{AssignTo: &c.refresh, Text: "Найти хосты", OnClicked: c.scan},
				},
			},
			LineEdit{AssignTo: &c.address, CueBanner: "IPv4 хоста, например 192.168.1.25", ToolTipText: "IPv4 хоста"},
			CustomWidget{
				AssignTo: &c.art, MinSize: Size{Height: 105}, StretchFactor: 1,
				InvalidatesOnResize: true, PaintMode: PaintBuffered, Paint: c.paint,
			},
			Label{Text: "Перетащите документы, таблицы или изображения в окно."},
			PushButton{AssignTo: &c.choose, Text: "Выбрать файлы и отправить", OnClicked: c.chooseFiles},
			Label{AssignTo: &c.status, Text: " ", MinSize: Size{Height: 42}, TextAlignment: AlignNear},
		},
	}).Create()
	if err != nil {
		return err
	}
	style := win.GetWindowLong(c.window.Handle(), win.GWL_STYLE)
	win.SetWindowLong(c.window.Handle(), win.GWL_STYLE, style&^(win.WS_THICKFRAME|win.WS_MAXIMIZEBOX))
	c.window.Closing().Attach(func(_ *bool, _ walk.CloseReason) {
		c.closed.Store(true)
		cancel()
	})
	if key, err := registry.OpenKey(registry.CURRENT_USER, clientSettings, registry.QUERY_VALUE); err == nil {
		saved, _, _ := key.GetStringValue("Host")
		_ = key.Close()
		_ = c.address.SetText(saved)
	}
	c.scan()
	c.showPending()
	c.window.Run()
	return nil
}

func (c *clientWindow) update(fn func()) {
	if !c.closed.Load() {
		c.window.Synchronize(func() {
			if !c.closed.Load() {
				fn()
			}
		})
	}
}

func (c *clientWindow) selectHost() {
	index := c.hostList.CurrentIndex()
	if index >= 0 && index < len(c.hosts) {
		_ = c.address.SetText(c.hosts[index].address)
	}
}

func (c *clientWindow) scan() {
	if c.searching || c.sending {
		return
	}
	c.searching = true
	c.refresh.SetEnabled(false)
	_ = c.status.SetText("Поиск хостов в локальной сети…")
	go func() {
		hosts, err := discover(c.ctx)
		c.update(func() {
			c.searching = false
			c.refresh.SetEnabled(!c.sending)
			c.hosts = hosts
			labels := make([]string, len(hosts))
			for i, host := range hosts {
				labels[i] = host.label
			}
			_ = c.hostList.SetModel(labels)
			if c.sending {
				return
			}
			if err != nil || len(hosts) == 0 {
				_ = c.status.SetText("Хосты не найдены. Введите IP-адрес из меню трея на хосте.")
				c.showPending()
				return
			}
			if len(hosts) == 1 && c.address.Text() == "" {
				_ = c.hostList.SetCurrentIndex(0)
			}
			_ = c.status.SetText(fmt.Sprintf("Найдено хостов: %d", len(hosts)))
			c.showPending()
		})
	}()
}

const clientSettings = `Software\AirPrintBridge\Client`

func (c *clientWindow) showPending() {
	if len(c.pending) > 0 {
		_ = c.choose.SetText("Отправить выбранные файлы")
		_ = c.status.SetText(fmt.Sprintf("Выбрано файлов: %d. Укажите хост и нажмите «Отправить».", len(c.pending)))
	}
}

func (c *clientWindow) acceptFiles(paths []string) {
	if c.sending {
		return
	}
	c.pending = append([]string(nil), paths...)
	c.showPending()
	c.send(paths)
}

func (c *clientWindow) chooseFiles() {
	if len(c.pending) > 0 {
		c.send(c.pending)
		return
	}
	dialog := walk.FileDialog{
		Title:  "Выберите файлы для печати",
		Filter: "Документы и изображения|*.pdf;*.png;*.jpg;*.jpeg;*.doc;*.docx;*.odt;*.rtf;*.xls;*.xlsx;*.ods;*.csv;*.ppt;*.pptx;*.odp;*.txt|Все файлы|*.*",
	}
	if ok, err := dialog.ShowOpenMultiple(c.window); err != nil {
		_ = c.status.SetText("Не удалось открыть окно выбора файлов.")
	} else if ok {
		c.acceptFiles(dialog.FilePaths)
	}
}

func (c *clientWindow) send(paths []string) {
	if c.sending || len(paths) == 0 {
		return
	}
	endpoint, err := hostURL(c.address.Text())
	if err != nil {
		_ = c.status.SetText(err.Error())
		return
	}
	c.pending = nil
	_ = c.choose.SetText("Выбрать файлы и отправить")
	if key, _, err := registry.CreateKey(registry.CURRENT_USER, clientSettings, registry.SET_VALUE); err == nil {
		_ = key.SetStringValue("Host", strings.TrimSpace(c.address.Text()))
		_ = key.Close()
	}
	c.sending = true
	c.started = time.Now()
	c.setSendingControls(true)
	_ = c.status.SetText("Подключение к хосту…")
	ctx, cancel := context.WithCancel(c.ctx)
	go c.animate(ctx)
	go func() {
		defer cancel()
		message := c.sendBatch(ctx, endpoint, paths)
		c.update(func() {
			c.sending = false
			c.setSendingControls(false)
			_ = c.status.SetText(message)
			_ = c.art.Invalidate()
		})
	}()
}

func (c *clientWindow) setSendingControls(sending bool) {
	c.choose.SetEnabled(!sending)
	c.hostList.SetEnabled(!sending)
	c.address.SetEnabled(!sending)
	c.refresh.SetEnabled(!sending && !c.searching)
}

func (c *clientWindow) sendBatch(ctx context.Context, endpoint string, paths []string) string {
	files, err := prepare(paths)
	if err != nil {
		return err.Error()
	}
	host, err := checkHost(ctx, endpoint)
	if err != nil {
		return err.Error()
	}
	for i, file := range files {
		name := filepath.Base(file.path)
		c.update(func() {
			_ = c.status.SetText(fmt.Sprintf("Отправка %d из %d · %s", i+1, len(files), name))
		})
		converted, cleanup, err := convertDocument(ctx, file)
		if err == nil {
			if host.Confirmation {
				c.update(func() {
					_ = c.status.SetText(fmt.Sprintf("Ожидание подтверждения на хосте · %d из %d", i+1, len(files)))
				})
			}
			err = sendFile(ctx, endpoint, converted)
		}
		cleanup()
		if err != nil {
			return fmt.Sprintf("Принято %d из %d. %s: %s", i, len(files), name, err)
		}
	}
	return fmt.Sprintf("В очередь Windows отправлено %d из %d · %s", len(files), len(files), host.Printer)
}

func (c *clientWindow) animate(ctx context.Context) {
	tick := time.NewTicker(33 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			c.update(func() { _ = c.art.Invalidate() })
		}
	}
}

func (c *clientWindow) paint(canvas *walk.Canvas, _ walk.Rectangle) error {
	if c.art == nil {
		return nil
	}
	bounds := c.art.ClientBounds()
	w, h := bounds.Width, bounds.Height
	rect := func(brush walk.Brush, x, y, width, height int) {
		_ = canvas.FillRectangle(brush, walk.Rectangle{X: x, Y: y, Width: width, Height: height})
	}
	rect(c.canvasBackground, 0, 0, w, h)
	left, right, y := w/5, w-w/5, h/2
	rect(c.track, left, y-1, right-left, 2)

	// A document travels toward the printer while the host handles the batch.
	x := left
	if c.sending {
		t := float64(time.Since(c.started).Milliseconds()%1500) / 1500
		eased := t * t * (3 - 2*t)
		x += int(float64(right-left-34) * eased)
	}
	rect(c.accent, x-18, y-22, 36, 44)
	rect(c.paper, x-10, y-13, 20, 26)
	rect(c.track, x-6, y-6, 12, 2)
	rect(c.track, x-6, y, 12, 2)
	rect(c.track, x-6, y+6, 8, 2)

	rect(c.ink, right-24, y-13, 48, 28)
	rect(c.paper, right-14, y-22, 28, 12)
	rect(c.paper, right-13, y+4, 26, 19)
	rect(c.track, right-8, y+11, 16, 2)
	rect(c.accent, right+14, y-6, 5, 5)
	return nil
}
