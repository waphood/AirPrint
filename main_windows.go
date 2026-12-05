package main

import (
	"airprint-bridge/internal/pcprint"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/OpenPrinting/goipp"
	"github.com/getlantern/systray"
	"github.com/grandcat/zeroconf"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

//go:embed tray.ico
var icon []byte

const (
	appName     = "AirPrint Bridge"
	settingsKey = `Software\AirPrintBridge`
	runKey      = `Software\Microsoft\Windows\CurrentVersion\Run`
)

var (
	spool              = windows.NewLazySystemDLL("winspool.drv")
	enumPrinters       = spool.NewProc("EnumPrintersW")
	deviceCapabilities = spool.NewProc("DeviceCapabilitiesW")
)

type printerInfo5 struct {
	name, port                                     *uint16
	attributes, deviceTimeout, transmissionTimeout uint32
}

func listPrinters() ([]printer, error) {
	const flags = 2 // PRINTER_ENUM_LOCAL
	const level = 5
	var size, count uint32
	ok, _, err := enumPrinters.Call(flags, 0, level, 0, 0,
		uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)))
	if ok != 0 || size == 0 {
		if ok == 0 {
			return nil, err
		}
		return nil, nil
	}
	buffer := make([]byte, size)
	ok, _, err = enumPrinters.Call(flags, 0, level,
		uintptr(unsafe.Pointer(&buffer[0])), uintptr(size),
		uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)))
	if ok == 0 {
		return nil, err
	}
	result := make([]printer, 0, count)
	for _, entry := range unsafe.Slice((*printerInfo5)(unsafe.Pointer(&buffer[0])), count) {
		color, _, _ := deviceCapabilities.Call(uintptr(unsafe.Pointer(entry.name)),
			uintptr(unsafe.Pointer(entry.port)), 32, 0, 0) // DC_COLORDEVICE
		result = append(result, printer{name: windows.UTF16PtrToString(entry.name), color: color == 1, papers: supportedPapers(entry.name, entry.port)})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].name < result[j].name })
	return result, nil
}

func supportedPapers(name, port *uint16) []string {
	// DC_PAPERS returns Windows DMPAPER identifiers.
	count, _, _ := deviceCapabilities.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(port)), 2, 0, 0)
	if count == 0 || count > 4096 {
		return nil
	}
	ids := make([]uint16, count)
	got, _, _ := deviceCapabilities.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(port)), 2, uintptr(unsafe.Pointer(&ids[0])), 0)
	if got > count {
		return nil
	}
	var papers []string
	for _, paper := range []struct {
		id   uint16
		name string
	}{{9, "A4"}, {11, "A5"}, {8, "A3"}, {1, "letter"}, {5, "legal"}} {
		if slices.Contains(ids[:got], paper.id) {
			papers = append(papers, paper.name)
		}
	}
	return papers
}

func utf16(s string) *uint16 {
	ptr, _ := windows.UTF16PtrFromString(s)
	return ptr
}

func alert(msg string, icon uint32) {
	_, _ = windows.MessageBox(0, utf16(msg), utf16(appName), icon)
}

func startOnLogin(exe string, enable bool) error {
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	if enable {
		return key.SetStringValue("AirPrintBridge", `"`+exe+`"`)
	}
	err = key.DeleteValue("AirPrintBridge")
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	return err
}

func autostartEnabled() bool {
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()
	_, _, err = key.GetStringValue("AirPrintBridge")
	return err == nil
}

func runPrint(renderer, dir string) func(context.Context, printer, io.Reader, string, options) error {
	return func(ctx context.Context, p printer, body io.Reader, format string, opts options) error {
		suffix := pcprint.ImageSuffix(format)
		pattern := "job-*.pdf"
		if suffix != "" {
			pattern = "job-*" + suffix
		}
		file, err := os.CreateTemp(dir, pattern)
		if err != nil {
			return err
		}
		defer os.Remove(file.Name())
		if suffix == "" {
			err = writeDocument(file, body, format)
		} else {
			err = writePrintImage(file, body, format)
		}
		closeErr := file.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		if opts.beforePrint != nil {
			if err := opts.beforePrint(ctx); err != nil {
				return err
			}
		}
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, renderer, "-appdata", dir, "-silent",
			"-print-to", p.name, "-print-settings", printSettings(opts), file.Name())
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		return cmd.Run()
	}
}

func main() {
	if len(os.Args) == 3 && os.Args[1] == "--confirm-print" {
		showPrintConfirmation(os.Args[2])
		return
	}
	mutex, err := windows.CreateMutex(nil, false, utf16(`Local\AirPrintBridge`))
	if mutex != 0 {
		defer windows.CloseHandle(mutex)
	}
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		alert("AirPrint Bridge уже запущен. Значок находится в трее рядом с часами.", windows.MB_ICONINFORMATION)
		return
	}
	if err != nil {
		alert(err.Error(), windows.MB_ICONERROR)
		return
	}
	exe, err := os.Executable()
	if err != nil {
		alert(err.Error(), windows.MB_ICONERROR)
		return
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(exe), pcprint.UpdateRequest)); err == nil {
		return
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		alert(err.Error(), windows.MB_ICONERROR)
		return
	}
	dir = filepath.Join(dir, "AirPrintBridge", "data")
	if err := os.MkdirAll(dir, 0700); err != nil {
		alert(err.Error(), windows.MB_ICONERROR)
		return
	}
	logPath := filepath.Join(dir, "bridge.log")
	if file, err := os.OpenFile(logPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600); err == nil {
		defer file.Close()
		log.SetOutput(file)
	}
	if jobs, _ := filepath.Glob(filepath.Join(dir, "job-*")); jobs != nil {
		for _, job := range jobs {
			_ = os.Remove(job)
		}
	}
	renderer := filepath.Join(filepath.Dir(exe), "SumatraPDF.exe")
	if _, err := os.Stat(renderer); err != nil {
		alert("Не найден SumatraPDF.exe. Запустите Install.cmd из комплекта.", windows.MB_ICONERROR)
		return
	}
	settings, _, err := registry.CreateKey(registry.CURRENT_USER, settingsKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		alert(err.Error(), windows.MB_ICONERROR)
		return
	}
	defer settings.Close()
	if _, _, err := settings.GetIntegerValue("Initialized"); errors.Is(err, registry.ErrNotExist) {
		if err := startOnLogin(exe, true); err != nil {
			alert(err.Error(), windows.MB_ICONERROR)
		} else if err := settings.SetDWordValue("Initialized", 1); err != nil {
			alert(err.Error(), windows.MB_ICONERROR)
		}
	}

	b := &bridge{busy: make(chan struct{}, 1), print: runPrint(renderer, dir), jobs: make(map[int]goipp.Attributes)}
	enabled, _, _ := settings.GetIntegerValue("PCClientsEnabled")
	b.pcEnabled.Store(enabled == 1)
	requireConfirmation, _, _ := settings.GetIntegerValue("ConfirmPCPrinting")
	b.pcConfirm.Store(requireConfirmation == 1)
	b.confirmPrint = requestPrintConfirmation(exe)
	server, err := launchBridge(b)
	if err != nil {
		alert("Не удалось открыть порт печати 8631. "+err.Error(), windows.MB_ICONERROR)
		return
	}
	defer server.Close()
	systray.Run(func() { tray(b, settings, exe, logPath, server) }, func() {})
}

func tray(b *bridge, settings registry.Key, exe, logPath string, server *http.Server) {
	systray.SetIcon(icon)
	systray.SetTooltip(appName)
	status := systray.AddMenuItem("Выберите принтер", "")
	status.Disable()
	printersMenu := systray.AddMenuItem("Принтер Windows", "")
	refresh := systray.AddMenuItem("Обновить список принтеров", "")
	auto := systray.AddMenuItemCheckbox("Запускать при входе в Windows", "", autostartEnabled())
	allowPC := systray.AddMenuItemCheckbox("Разрешить задания от ПК в локальной сети", "", b.pcEnabled.Load())
	confirmPC := systray.AddMenuItemCheckbox("Подтверждать печать от клиентов", "", b.pcConfirm.Load())
	hostAddress := systray.AddMenuItem("Адрес этого хоста", "")
	showLog := systray.AddMenuItem("Открыть журнал", "")
	systray.AddSeparator()
	quit := systray.AddMenuItem("Выход", "Остановить AirPrint до следующего запуска")
	go func() {
		selected, _, _ := settings.GetStringValue("Printer")
		choices := make(chan string)
		stop := make(chan struct{})
		defer close(stop)
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		updateTick := time.NewTicker(2 * time.Second)
		defer updateTick.Stop()
		updatePath := filepath.Join(filepath.Dir(exe), pcprint.UpdateRequest)
		var mdns *zeroconf.Server
		items := make(map[string]*systray.MenuItem)
		var available []printer
		update := func() {
			systray.SetTooltip(appName)
			b.selected.Store(nil)
			if mdns != nil {
				mdns.Shutdown()
				mdns = nil
			}
			status.SetTitle("Выберите принтер")
			if selected != "" {
				status.SetTitle("Принтер недоступен: " + selected)
			}
			for _, p := range available {
				item := items[p.name]
				if p.name != selected {
					item.Uncheck()
					continue
				}
				item.Check()
				b.selected.Store(&p)
				published, err := advertise(p)
				if err != nil {
					log.Printf("mDNS: %v", err)
					status.SetTitle("AirPrint ожидает сеть")
					return
				}
				mdns = published
				status.SetTitle("AirPrint: " + p.name)
				systray.SetTooltip(appName + " — " + p.name)
			}
		}
		reload := func() {
			list, err := listPrinters()
			if err != nil {
				log.Printf("EnumPrinters: %v", err)
				return
			}
			for _, item := range items {
				item.Hide()
			}
			available = list
			for _, p := range available {
				item := items[p.name]
				if item != nil {
					item.Show()
					continue
				}
				item = printersMenu.AddSubMenuItemCheckbox(p.name, "", false)
				items[p.name] = item
				go func(name string, item *systray.MenuItem) {
					for {
						select {
						case <-stop:
							return
						case <-item.ClickedCh:
							select {
							case choices <- name:
							case <-stop:
								return
							}
						}
					}
				}(p.name, item)
			}
			update()
		}
		reload()
		for {
			select {
			case <-updateTick.C:
				if _, err := os.Stat(updatePath); err == nil {
					status.SetTitle("Завершение заданий перед обновлением…")
					if mdns != nil {
						mdns.Shutdown()
					}
					_ = server.Shutdown(context.Background())
					systray.Quit()
					return
				}
			case <-tick.C:
				if mdns == nil && selected != "" {
					update()
				}
			case <-refresh.ClickedCh:
				reload()
			case selected = <-choices:
				if err := settings.SetStringValue("Printer", selected); err != nil {
					alert(err.Error(), windows.MB_ICONERROR)
				}
				update()
			case <-auto.ClickedCh:
				enable := !auto.Checked()
				if err := startOnLogin(exe, enable); err != nil {
					alert(err.Error(), windows.MB_ICONERROR)
				} else if enable {
					auto.Check()
				} else {
					auto.Uncheck()
				}
			case <-allowPC.ClickedCh:
				enable := !b.pcEnabled.Load()
				var value uint32
				if enable {
					value = 1
				}
				if err := settings.SetDWordValue("PCClientsEnabled", value); err != nil {
					alert(err.Error(), windows.MB_ICONERROR)
					continue
				}
				b.pcEnabled.Store(enable)
				if enable {
					allowPC.Check()
				} else {
					allowPC.Uncheck()
				}
			case <-confirmPC.ClickedCh:
				enable := !b.pcConfirm.Load()
				var value uint32
				if enable {
					value = 1
				}
				if err := settings.SetDWordValue("ConfirmPCPrinting", value); err != nil {
					alert(err.Error(), windows.MB_ICONERROR)
					continue
				}
				b.pcConfirm.Store(enable)
				if enable {
					confirmPC.Check()
				} else {
					confirmPC.Uncheck()
				}
			case <-hostAddress.ClickedCh:
				alert(hostAddresses(), windows.MB_ICONINFORMATION)
			case <-showLog.ClickedCh:
				if err := exec.Command("notepad.exe", logPath).Start(); err != nil {
					alert(fmt.Sprintf("Журнал: %s\n%v", logPath, err), windows.MB_ICONERROR)
				}
			case <-quit.ClickedCh:
				if mdns != nil {
					mdns.Shutdown()
				}
				systray.Quit()
				return
			}
		}
	}()
}

func hostAddresses() string {
	addrs, _ := net.InterfaceAddrs()
	var addresses []string
	for _, addr := range addrs {
		subnet, ok := addr.(*net.IPNet)
		if ok && subnet.IP.To4() != nil && subnet.IP.IsGlobalUnicast() {
			addresses = append(addresses, subnet.IP.String())
		}
	}
	if len(addresses) == 0 {
		return "У хоста пока нет адреса IPv4 в локальной сети."
	}
	sort.Strings(addresses)
	return "Введите подходящий адрес этого ПК в клиенте:\n\n" + strings.Join(addresses, "\n")
}
