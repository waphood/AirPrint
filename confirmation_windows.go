package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"

	"golang.org/x/sys/windows"
)

const confirmationTimeout = 45 * time.Second

func requestPrintConfirmation(exe string) func(context.Context, string, string, int64) error {
	return func(ctx context.Context, address, printer string, size int64) error {
		ctx, cancel := context.WithTimeout(ctx, confirmationTimeout)
		defer cancel()
		message := fmt.Sprintf("Напечатать задание с ПК %s?\n\nПринтер: %s\nРазмер: %.1f МБ\n\n«Да» отправит задание на печать. «Нет» отклонит его.", address, printer, float64(size)/(1<<20))
		err := exec.CommandContext(ctx, exe, "--confirm-print", message).Run()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return errConfirmationExpired
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			return nil
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 2 {
			return errPrintDeclined
		}
		return errConfirmationUnavailable
	}
}

func showPrintConfirmation(message string) {
	// If the parent exits abruptly, the dialog still closes on its own.
	timer := time.AfterFunc(confirmationTimeout+time.Second, func() { os.Exit(3) })
	defer timer.Stop()
	result, err := windows.MessageBox(0, utf16(message), utf16("AirPrint Bridge — подтверждение печати"),
		windows.MB_YESNO|windows.MB_ICONQUESTION|windows.MB_DEFBUTTON2|windows.MB_TOPMOST|windows.MB_SETFOREGROUND)
	if err != nil || result == 0 {
		os.Exit(3)
	}
	const idYes = 6
	if result != idYes {
		os.Exit(2)
	}
}
