//go:build darwin && !wailsdesktop

package main

import (
	"log"
	"os"
	"path/filepath"
)

func openDesktopWindow(dashboardURL string, _ bool, initialTaskbarAction string, shutdownSignals ...<-chan os.Signal) {
	executable, err := os.Executable()
	if err != nil {
		log.Printf("[Desktop] Could not locate Splixo app executable: %v", err)
		return
	}
	launchNativeDesktopUI(
		filepath.Join(filepath.Dir(executable), "SplixoNative"),
		dashboardURL,
		initialTaskbarAction,
		shutdownSignals...,
	)
}
