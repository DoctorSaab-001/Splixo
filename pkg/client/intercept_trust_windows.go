//go:build windows

package client

import (
	"crypto/x509"
	"fmt"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// isInterceptCATrusted reports whether the Splixo Root CA thumbprint exists in
// the current user's Trusted Root Certification Authorities store.
func isInterceptCATrusted(cert *x509.Certificate) bool {
	if cert == nil {
		return false
	}
	thumbprint := certificateThumbprint(cert)
	key, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\SystemCertificates\Root\Certificates\`+thumbprint, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	_ = key.Close()
	return true
}

// installInterceptCATrust invokes the native certutil per-user trust flow. No
// elevation is needed; Windows may show its own Yes/No trust confirmation.
func installInterceptCATrust(certPath string) error {
	output, err := execHidden("certutil", "-user", "-addstore", "Root", certPath).CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(string(output))
		if detail == "" {
			return fmt.Errorf("certutil could not add the Splixo Root CA: %w", err)
		}
		return fmt.Errorf("certutil could not add the Splixo Root CA: %w: %s", err, detail)
	}
	return nil
}

// uninstallInterceptCATrust removes the Splixo Root CA from the current user's
// Trusted Root store without requiring elevation.
func uninstallInterceptCATrust(cert *x509.Certificate) error {
	if cert == nil {
		return nil
	}
	thumbprint := certificateThumbprint(cert)
	output, err := execHidden("certutil", "-user", "-delstore", "Root", thumbprint).CombinedOutput()
	if err != nil {
		detail := strings.TrimSpace(string(output))
		if detail == "" {
			return fmt.Errorf("certutil could not remove the Splixo Root CA: %w", err)
		}
		return fmt.Errorf("certutil could not remove the Splixo Root CA: %w: %s", err, detail)
	}
	return nil
}
