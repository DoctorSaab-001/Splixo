//go:build windows

package main

import (
	"errors"
	"log"
	"os"
	"path/filepath"
)

func configureFileLogging() error {
	localAppData := os.Getenv("LOCALAPPDATA")
	if localAppData == "" {
		return errors.New("LOCALAPPDATA is not set")
	}

	logDirectory := filepath.Join(localAppData, "Splixo", "logs")
	if err := os.MkdirAll(logDirectory, 0700); err != nil {
		return err
	}
	logFile, err := os.OpenFile(filepath.Join(logDirectory, "Splixo.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	log.SetOutput(logFile)
	return nil
}
