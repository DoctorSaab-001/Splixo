package client

import (
	"errors"
	"fmt"
	"syscall"
)

type networkBindingStatus struct {
	CloudflareWARPDetected       bool   `json:"cloudflareWarpDetected"`
	CloudflareWARPServicePresent bool   `json:"cloudflareWarpServicePresent"`
	CloudflareWARPAdapterPresent bool   `json:"cloudflareWarpAdapterPresent"`
	CloudflareWARPConnected      bool   `json:"cloudflareWarpConnected"`
	CloudflareWARPConnecting     bool   `json:"cloudflareWarpConnecting"`
	CloudflareWARPStateKnown     bool   `json:"cloudflareWarpStateKnown"`
	CheckError                   string `json:"checkError,omitempty"`
}

var cloudflareWARPStatusFn = cloudflareWARPStatus

func currentWARPStatus() (networkBindingStatus, error) {
	return cloudflareWARPStatusFn()
}

func cloudflareWARPStatus() (networkBindingStatus, error) {
	servicePresent, adapterPresent, adapterActive, componentsErr := detectCloudflareWARPComponents()
	connected, connecting, stateKnown, statusErr := queryCloudflareWARPStatus()
	status := networkBindingStatusFor(servicePresent, adapterPresent, adapterActive, connected, connecting, stateKnown)
	err := errors.Join(componentsErr, statusErr)
	if err != nil {
		status.CheckError = redactDiagnosticText(err.Error())
		return status, fmt.Errorf("check Cloudflare WARP state: %w", err)
	}
	return status, nil
}

func networkBindingStatusFor(servicePresent, adapterPresent, adapterActive, cliConnected, cliConnecting, stateKnown bool) networkBindingStatus {
	return networkBindingStatus{
		CloudflareWARPDetected:       servicePresent || adapterPresent,
		CloudflareWARPServicePresent: servicePresent,
		CloudflareWARPAdapterPresent: adapterPresent,
		CloudflareWARPConnected:      stateKnown && cliConnected && adapterPresent && adapterActive,
		CloudflareWARPConnecting:     stateKnown && cliConnecting,
		CloudflareWARPStateKnown:     stateKnown,
	}
}

func warpRouterConflictActive(status networkBindingStatus) bool {
	return status.CloudflareWARPConnected || status.CloudflareWARPConnecting
}

func formatAdapterAccessDenied(err error) string {
	adapter := "selected adapter"
	var accessDenied *adapterAccessDeniedError
	if errors.As(err, &accessDenied) && accessDenied.adapter != "" {
		adapter = accessDenied.adapter
	}
	code := "WSAEACCES (10013)"
	var errno syscall.Errno
	if errors.As(err, &errno) && errno != syscall.Errno(10013) {
		code = fmt.Sprintf("socket access denied (%d)", errno)
	}
	return fmt.Sprintf("Windows or a security/VPN filter blocked adapter %q (%s).", adapter, code)
}
