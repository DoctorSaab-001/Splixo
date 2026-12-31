//go:build !windows

package client

import (
	"crypto/x509"
	"errors"
)

func isInterceptCATrusted(cert *x509.Certificate) bool {
	return false
}

func installInterceptCATrust(certPath string) error {
	return errors.New("Zero-Trace Browser Intercept trust installation is available on Windows only")
}

func uninstallInterceptCATrust(cert *x509.Certificate) error {
	return errors.New("Zero-Trace Browser Intercept trust removal is available on Windows only")
}
