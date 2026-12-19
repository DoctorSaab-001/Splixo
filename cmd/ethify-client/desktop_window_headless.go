//go:build (linux || darwin) && headless && !wailsdesktop

package main

import (
	"log"
	"os"
)

// openDesktopWindow provides an explicit headless fallback for CI and service
// builds that do not package a native desktop frontend.
func openDesktopWindow(dashboardURL string, _ bool, _ string, _ ...<-chan os.Signal) {
	log.Printf("[Desktop] Native shell unavailable in this headless build; dashboard: %s", dashboardURL)
}
