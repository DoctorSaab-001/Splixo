//go:build !windows

package main

import "os/exec"

func hideChildWindow(command *exec.Cmd) {}
