//go:build windows

package secret

import (
	"os"
	"syscall"
	"unsafe"
)

const enableEchoInput = 0x0004

var (
	kernel32           = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleMode = kernel32.NewProc("GetConsoleMode")
	procSetConsoleMode = kernel32.NewProc("SetConsoleMode")
)

func disableEcho(f *os.File) (func() error, error) {
	h := syscall.Handle(f.Fd())
	var mode uint32
	r1, _, err := procGetConsoleMode.Call(uintptr(h), uintptr(unsafe.Pointer(&mode)))
	if r1 == 0 {
		return func() error { return nil }, err
	}
	newMode := mode &^ uint32(enableEchoInput)
	r1, _, err = procSetConsoleMode.Call(uintptr(h), uintptr(newMode))
	if r1 == 0 {
		return func() error { return nil }, err
	}
	return func() error {
		r1, _, err := procSetConsoleMode.Call(uintptr(h), uintptr(mode))
		if r1 == 0 {
			return err
		}
		return nil
	}, nil
}
