//go:build windows

package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

func showFirewallSetupError(message string) {
	text, err := windows.UTF16PtrFromString(message)
	if err != nil {
		return
	}
	title, err := windows.UTF16PtrFromString("Splixo Firewall Setup")
	if err != nil {
		return
	}
	user32 := windows.NewLazySystemDLL("user32.dll")
	_, _, _ = user32.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), 0x10)
}
