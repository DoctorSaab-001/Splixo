//go:build windows

package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var getBestRoute2 = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetBestRoute2")

var (
	errWARPNotConfirmed           = errors.New("Cloudflare WARP is not confirmed connected")
	errDestinationNotViaWARP      = errors.New("destination does not route through the Cloudflare WARP tunnel")
	errWARPRouteLookupUnavailable = errors.New("could not verify the destination route through Cloudflare WARP")
)

func newWARPSystemRouteHTTPClient() (*http.Client, error) {
	status, err := cloudflareWARPStatus()
	if err != nil || !status.CloudflareWARPStateKnown || !status.CloudflareWARPConnected {
		return nil, errWARPNotConfirmed
	}

	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, remoteAddress string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(remoteAddress)
			if err != nil {
				return nil, fmt.Errorf("parse download destination: %w", err)
			}
			addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, fmt.Errorf("resolve download destination: %w", err)
			}
			var routeErrors []error
			for _, address := range addresses {
				ip, ok := netip.AddrFromSlice(address.IP)
				if !ok {
					continue
				}
				ip = ip.Unmap()
				viaWARP, err := destinationRoutesThroughWARP(ip)
				if err != nil {
					routeErrors = append(routeErrors, err)
					continue
				}
				if !viaWARP {
					continue
				}
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if err == nil {
					return conn, nil
				}
				routeErrors = append(routeErrors, err)
			}
			if len(routeErrors) > 0 {
				return nil, errors.Join(errDestinationNotViaWARP, errors.Join(routeErrors...))
			}
			return nil, errDestinationNotViaWARP
		},
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   downloadWorkersPerNetwork,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 45 * time.Second,
	}
	return &http.Client{Transport: transport}, nil
}

func destinationRoutesThroughWARP(destination netip.Addr) (bool, error) {
	status, err := cloudflareWARPStatus()
	if err != nil || !status.CloudflareWARPStateKnown || !status.CloudflareWARPConnected {
		return false, errWARPNotConfirmed
	}
	warpIndex, err := cloudflareWARPInterfaceIndex()
	if err != nil {
		return false, errors.Join(errWARPRouteLookupUnavailable, err)
	}
	routeIndex, err := bestRouteInterfaceIndex(destination)
	if err != nil {
		return false, errors.Join(errWARPRouteLookupUnavailable, err)
	}
	return routeUsesWARPInterface(routeIndex, warpIndex), nil
}

func routeUsesWARPInterface(routeIndex, warpIndex int) bool {
	return routeIndex > 0 && warpIndex > 0 && routeIndex == warpIndex
}

func cloudflareWARPInterfaceIndex() (int, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return 0, fmt.Errorf("list interfaces: %w", err)
	}
	var selected int
	for _, iface := range interfaces {
		if !strings.Contains(strings.ToLower(iface.Name), "cloudflarewarp") || iface.Flags&net.FlagUp == 0 {
			continue
		}
		if selected != 0 {
			return 0, errors.New("multiple active Cloudflare WARP interfaces were found")
		}
		selected = iface.Index
	}
	if selected == 0 {
		return 0, errors.New("active Cloudflare WARP interface was not found")
	}
	return selected, nil
}

func bestRouteInterfaceIndex(destination netip.Addr) (int, error) {
	if !destination.IsValid() {
		return 0, errors.New("invalid destination IP address")
	}
	if err := getBestRoute2.Find(); err != nil {
		return 0, fmt.Errorf("load GetBestRoute2: %w", err)
	}
	var destinationSockaddr windows.RawSockaddrInet
	if destination.Is4() {
		sockaddr := (*windows.RawSockaddrInet4)(unsafe.Pointer(&destinationSockaddr))
		sockaddr.Family = windows.AF_INET
		sockaddr.Addr = destination.As4()
	} else {
		sockaddr := (*windows.RawSockaddrInet6)(unsafe.Pointer(&destinationSockaddr))
		sockaddr.Family = windows.AF_INET6
		sockaddr.Addr = destination.As16()
	}
	var bestRoute windows.MibIpForwardRow2
	var bestSource windows.RawSockaddrInet
	result, _, _ := getBestRoute2.Call(
		0,
		0,
		0,
		uintptr(unsafe.Pointer(&destinationSockaddr)),
		0,
		uintptr(unsafe.Pointer(&bestRoute)),
		uintptr(unsafe.Pointer(&bestSource)),
	)
	if result != 0 {
		return 0, fmt.Errorf("GetBestRoute2: %w", syscall.Errno(result))
	}
	return int(bestRoute.InterfaceIndex), nil
}

func localRouterPhysicalUnderlayName() (string, error) {
	var table *windows.MibIpForwardTable2
	if err := windows.GetIpForwardTable2(windows.AF_INET, &table); err != nil {
		return "", fmt.Errorf("read IPv4 routes: %w", err)
	}
	if table == nil {
		return "", errors.New("IPv4 route table is empty")
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))

	type candidate struct {
		index  uint32
		metric uint64
		name   string
	}
	var candidates []candidate
	for _, route := range table.Rows() {
		prefix, ok := localRouterRoutePrefix(route)
		if !ok || prefix != "0.0.0.0/0" || route.InterfaceIndex == 0 {
			continue
		}
		alias, err := windowsInterfaceAlias(route.InterfaceIndex)
		if err != nil {
			continue
		}
		lowerAlias := strings.ToLower(alias)
		if strings.Contains(lowerAlias, "cloudflare") || strings.EqualFold(alias, localRouterAdapterName) {
			continue
		}
		ifaceMetric := uint64(0)
		ipInterface := windows.MibIpInterfaceRow{Family: windows.AF_INET, InterfaceIndex: route.InterfaceIndex}
		if err := windows.GetIpInterfaceEntry(&ipInterface); err == nil {
			ifaceMetric = uint64(ipInterface.Metric)
		}
		candidates = append(candidates, candidate{
			index:  route.InterfaceIndex,
			metric: uint64(route.Metric) + ifaceMetric,
			name:   alias,
		})
	}
	if len(candidates) == 0 {
		return "", errors.New("no physical IPv4 default route was found beneath Cloudflare WARP")
	}
	best := candidates[0]
	for _, candidate := range candidates[1:] {
		if candidate.metric < best.metric || (candidate.metric == best.metric && candidate.index < best.index) {
			best = candidate
		}
	}
	return best.name, nil
}

func warpRouterConflictMessage(adapter string) string {
	if strings.TrimSpace(adapter) == "" {
		adapter = "your physical network adapter"
	}
	return fmt.Sprintf(
		"Multi-WAN Router can't run while Cloudflare WARP is connected. Your connection keeps working normally on %s. Turn WARP off to use the router.",
		adapter,
	)
}

func warpRouterConnectingMessage(adapter string) string {
	if strings.TrimSpace(adapter) == "" {
		adapter = "your physical network adapter"
	}
	return fmt.Sprintf(
		"Multi-WAN Router can't run while Cloudflare WARP is connecting. Your connection keeps working normally on %s. Turn WARP off to use the router.",
		adapter,
	)
}

func localRouterWARPConflict() (bool, string, error) {
	status, err := cloudflareWARPStatus()
	if err != nil || !status.CloudflareWARPStateKnown {
		return false, "", errors.New("Cloudflare WARP connection state could not be verified. Multi-WAN Router remains off.")
	}
	if !warpRouterConflictActive(status) {
		return false, "", nil
	}
	adapter, err := localRouterPhysicalUnderlayName()
	if err != nil {
		adapter = "the active physical network adapter"
	}
	if status.CloudflareWARPConnecting && !status.CloudflareWARPConnected {
		return true, warpRouterConnectingMessage(adapter), nil
	}
	return true, warpRouterConflictMessage(adapter), nil
}

func localRouterWARPGuard() error {
	conflict, message, err := localRouterWARPConflict()
	if err != nil {
		return err
	}
	if conflict {
		return errors.New(message)
	}
	return nil
}
