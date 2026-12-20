//go:build windows

package main

import (
	"os/exec"
	"testing"
)

func TestHideChildWindow(t *testing.T) {
	command := exec.Command("child.exe")
	hideChildWindow(command)

	if command.SysProcAttr == nil || !command.SysProcAttr.HideWindow {
		t.Fatal("child process must set HideWindow")
	}
	if command.SysProcAttr.CreationFlags&createNoWindow == 0 {
		t.Fatal("child process must set CREATE_NO_WINDOW")
	}
}
