//go:build windows && wailsdesktop

package main

import "os"

func openDesktopWindow(dashboardURL string, skipSingleInstance bool, initialTaskbarAction string, shutdownSignals ...<-chan os.Signal) {
	openWailsDesktopWindow(dashboardURL, skipSingleInstance, initialTaskbarAction, shutdownSignals...)
}
