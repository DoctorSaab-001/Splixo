//go:build !windows

package client

import (
	"errors"
	"net/http"
	"net/netip"
)

var (
	errWARPNotConfirmed           = errors.New("cloudflare WARP is not confirmed connected")
	errDestinationNotViaWARP      = errors.New("destination does not route through the Cloudflare WARP tunnel")
	errWARPRouteLookupUnavailable = errors.New("could not verify the destination route through Cloudflare WARP")
)

func newWARPSystemRouteHTTPClient() (*http.Client, error) {
	return nil, errWARPNotConfirmed
}

//nolint:unused
func destinationRoutesThroughWARP(netip.Addr) (bool, error) {
	return false, errWARPRouteLookupUnavailable
}

//nolint:unused
func routeUsesWARPInterface(routeIndex, warpIndex int) bool {
	return routeIndex > 0 && warpIndex > 0 && routeIndex == warpIndex
}

//nolint:unused
func localRouterPhysicalUnderlayName() (string, error) {
	return "", errWARPRouteLookupUnavailable
}

//nolint:unused
func warpRouterConflictMessage(adapter string) string {
	if adapter == "" {
		adapter = "your physical network adapter"
	}
	return "Multi-WAN Router can't run while Cloudflare WARP is connected. Your connection keeps working normally on " + adapter + ". Turn WARP off to use the router."
}

func warpRouterConnectingMessage(adapter string) string {
	if adapter == "" {
		adapter = "your physical network adapter"
	}
	return "Multi-WAN Router can't run while Cloudflare WARP is connecting. Your connection keeps working normally on " + adapter + ". Turn WARP off to use the router."
}

//nolint:unused
func localRouterWARPConflict() (bool, string, error) {
	return false, "", errWARPRouteLookupUnavailable
}

//nolint:unused
func localRouterWARPGuard() error {
	return errWARPRouteLookupUnavailable
}
