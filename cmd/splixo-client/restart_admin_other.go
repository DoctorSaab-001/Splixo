//go:build !windows && cgo

package main

import "errors"

//nolint:unused
func restartAsAdministrator(string, string) error {
	return errors.New("administrator restart is only available on Windows")
}
