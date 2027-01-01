package main

import (
	"log"
	"os"
	"os/exec"
	"strings"
)

func launchNativeDesktopUI(nativeUI, dashboardURL, initialTaskbarAction string, shutdownSignals ...<-chan os.Signal) {
	if _, err := os.Stat(nativeUI); err != nil {
		log.Printf("[Desktop] Native UI is unavailable at %s: %v", nativeUI, err)
		return
	}

	args := []string{"--service-url=" + strings.TrimRight(dashboardURL, "/") + "/"}
	if initialTaskbarAction != "" {
		args = append(args, "--taskbar-action="+initialTaskbarAction)
	}
	command := exec.Command(nativeUI, args...)
	if err := command.Start(); err != nil {
		log.Printf("[Desktop] Could not start native UI: %v", err)
		return
	}
	log.Printf("[Desktop] Started native UI (PID %d).", command.Process.Pid)

	exited := make(chan error, 1)
	go func() {
		exited <- command.Wait()
	}()
	if len(shutdownSignals) == 0 || shutdownSignals[0] == nil {
		if err := <-exited; err != nil {
			log.Printf("[Desktop] Native UI exited: %v", err)
		}
		return
	}

	select {
	case err := <-exited:
		if err != nil {
			log.Printf("[Desktop] Native UI exited: %v", err)
		}
	case signal := <-shutdownSignals[0]:
		log.Printf("[Desktop] Shutting down native UI after %s.", signal)
		if err := command.Process.Kill(); err != nil {
			log.Printf("[Desktop] Could not stop native UI: %v", err)
		}
		if err := <-exited; err != nil {
			log.Printf("[Desktop] Native UI exited: %v", err)
		}
	}
}
