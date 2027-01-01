//go:build windows

package main

import (
	"fmt"
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
)

//nolint:unused
func restartAsAdministrator(executable, httpAddress string) error {
	verb, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return fmt.Errorf("prepare Windows elevation request: %w", err)
	}
	file, err := windows.UTF16PtrFromString(executable)
	if err != nil {
		return fmt.Errorf("prepare Splixo executable path: %w", err)
	}
	args, err := windows.UTF16PtrFromString("--restart-as-admin --http " + strconv.Quote(httpAddress))
	if err != nil {
		return fmt.Errorf("prepare Splixo restart arguments: %w", err)
	}

	shell32 := windows.NewLazySystemDLL("shell32.dll")
	shellExecute := shell32.NewProc("ShellExecuteW")
	if err := shell32.Load(); err != nil {
		return fmt.Errorf("load Windows shell: %w", err)
	}
	result, _, _ := shellExecute.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(file)), uintptr(unsafe.Pointer(args)), 0, 1)
	if result <= 32 {
		return fmt.Errorf("windows could not restart Splixo as Administrator (ShellExecuteW error %d)", result)
	}
	return nil
}
