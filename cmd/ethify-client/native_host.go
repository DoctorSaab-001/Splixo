package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	nativeHostMaxMessageSize = 1 << 20
	ethifyDashboardPortFirst = 18889
	ethifyDashboardPortLast  = 18899
)

func nativeMessagingHostRequested(args []string) bool {
	for _, arg := range args {
		if arg == "--native-host" || strings.HasPrefix(arg, "--parent-window=") ||
			strings.HasPrefix(arg, "chrome-extension://") && isNativeMessagingExtensionOrigin(arg) {
			return true
		}
	}
	return false
}

func isNativeMessagingExtensionOrigin(origin string) bool {
	const prefix = "chrome-extension://"
	if !strings.HasPrefix(origin, prefix) || !strings.HasSuffix(origin, "/") {
		return false
	}
	return validNativeHostExtensionID(strings.TrimSuffix(strings.TrimPrefix(origin, prefix), "/"))
}

type nativeHostRequest struct {
	Action      string `json:"action"`
	ExtensionID string `json:"extensionId"`
}

type nativeHostResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
	URL   string `json:"url,omitempty"`
}

func runNativeMessagingHost() error {
	for {
		var size uint32
		if err := binary.Read(os.Stdin, binary.LittleEndian, &size); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("read native message length: %w", err)
		}
		if size == 0 || size > nativeHostMaxMessageSize {
			return fmt.Errorf("native message size %d is invalid", size)
		}
		payload := make([]byte, size)
		if _, err := io.ReadFull(os.Stdin, payload); err != nil {
			return fmt.Errorf("read native message: %w", err)
		}
		var request nativeHostRequest
		if err := json.Unmarshal(payload, &request); err != nil {
			return writeNativeHostResponse(nativeHostResponse{Error: "invalid native-host request"})
		}
		if request.Action != "ensure-running" {
			if err := writeNativeHostResponse(nativeHostResponse{Error: "unsupported native-host action"}); err != nil {
				return err
			}
			continue
		}
		serviceURL, err := ensureEthifyService(request.ExtensionID)
		if err != nil {
			if writeErr := writeNativeHostResponse(nativeHostResponse{Error: err.Error()}); writeErr != nil {
				return writeErr
			}
			continue
		}
		if err := writeNativeHostResponse(nativeHostResponse{OK: true, URL: serviceURL}); err != nil {
			return err
		}
	}
}

func writeNativeHostResponse(response nativeHostResponse) error {
	payload, err := json.Marshal(response)
	if err != nil {
		return fmt.Errorf("encode native-host response: %w", err)
	}
	if len(payload) > nativeHostMaxMessageSize {
		return errors.New("native-host response exceeds the message limit")
	}
	if err := binary.Write(os.Stdout, binary.LittleEndian, uint32(len(payload))); err != nil {
		return fmt.Errorf("write native-host response length: %w", err)
	}
	if _, err := os.Stdout.Write(payload); err != nil {
		return fmt.Errorf("write native-host response: %w", err)
	}
	return nil
}

func ensureEthifyService(extensionID string) (string, error) {
	if !validNativeHostExtensionID(extensionID) {
		return "", errors.New("invalid browser extension ID")
	}
	client := &http.Client{Timeout: 250 * time.Millisecond}
	if serviceURL := findEthifyService(client, extensionID); serviceURL != "" {
		stopStaleEthifyServices(client, serviceURL, extensionID)
		return serviceURL, nil
	}
	address, err := availableEthifyAddress()
	if err != nil {
		return "", err
	}
	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locate Splixo executable: %w", err)
	}
	command := exec.Command(executable, "--daemon", "--no-browser", "--service", "--http", address)
	hideChildWindow(command)
	command.Stdin = nil
	command.Stdout = nil
	command.Stderr = nil
	if err := command.Start(); err != nil {
		return "", fmt.Errorf("start Splixo: %w", err)
	}
	if err := command.Process.Release(); err != nil {
		return "", fmt.Errorf("release Splixo process: %w", err)
	}

	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		if ethifyServiceReady(client, ethifyDashboardURL(address), extensionID) {
			if err := writeEthifyServiceAddress(address); err != nil {
				return "", err
			}
			return ethifyDashboardURL(address), nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return "", errors.New("the Splixo service did not start")
}

func validNativeHostExtensionID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, char := range id {
		if char < 'a' || char > 'p' {
			return false
		}
	}
	return true
}

func stopStaleEthifyServices(client *http.Client, activeURL, extensionID string) {
	stopStaleEthifyServicesAt(client, activeURL, extensionID, ethifyServiceAddresses())
}

func stopStaleEthifyServicesAt(client *http.Client, activeURL, extensionID string, addresses []string) {
	for _, address := range addresses {
		serviceURL := ethifyDashboardURL(address)
		if serviceURL == activeURL || !ethifyServiceReady(client, serviceURL, extensionID) || ethifyServiceElevated(client, serviceURL) {
			continue
		}
		request, err := http.NewRequest(http.MethodPost, serviceURL+"/api/shutdown", nil)
		if err != nil {
			log.Printf("[Splixo] Could not create stale-service shutdown request: %v", err)
			continue
		}
		request.Header.Set("X-Splixo-Request", "1")
		response, err := client.Do(request)
		if err != nil {
			log.Printf("[Splixo] Could not stop stale local service at %s: %v", serviceURL, err)
			continue
		}
		_ = response.Body.Close()
		if response.StatusCode != http.StatusOK {
			log.Printf("[Splixo] Stale local service at %s refused shutdown: %s", serviceURL, response.Status)
		}
	}
}

func findEthifyService(client *http.Client, extensionID string) string {
	return findEthifyServiceAt(client, extensionID, ethifyServiceAddresses())
}

func findEthifyServiceAt(client *http.Client, extensionID string, addresses []string) string {
	var fallback string
	for _, address := range addresses {
		serviceURL := ethifyDashboardURL(address)
		if !ethifyServiceReady(client, serviceURL, extensionID) {
			continue
		}
		if ethifyServiceElevated(client, serviceURL) {
			return serviceURL
		}
		if fallback == "" {
			fallback = serviceURL
		}
	}
	return fallback
}

func findExistingEthifyDashboard(client *http.Client) string {
	return findExistingEthifyDashboardAt(client, ethifyServiceAddresses())
}

func findExistingEthifyDashboardAt(client *http.Client, addresses []string) string {
	var fallback string
	for _, address := range addresses {
		serviceURL := ethifyDashboardURL(address)
		response, err := client.Get(serviceURL + "/api/status")
		if err != nil {
			continue
		}
		_ = response.Body.Close()
		if response.StatusCode != http.StatusOK {
			continue
		}
		if ethifyServiceElevated(client, serviceURL) {
			return serviceURL
		}
		if fallback == "" {
			fallback = serviceURL
		}
	}
	return fallback
}

func ethifyServiceAddresses() []string {
	addresses := make([]string, 0, ethifyDashboardPortLast-ethifyDashboardPortFirst+2)
	seen := make(map[string]struct{})
	add := func(address string) {
		if _, exists := seen[address]; exists {
			return
		}
		if _, _, err := net.SplitHostPort(address); err != nil {
			return
		}
		seen[address] = struct{}{}
		addresses = append(addresses, address)
	}
	if address, err := readEthifyServiceAddress(); err == nil {
		add(address)
	}
	for port := ethifyDashboardPortFirst; port <= ethifyDashboardPortLast; port++ {
		add(net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	}
	return addresses
}

func ethifyServiceAddressPath() (string, error) {
	configDir := os.Getenv("LOCALAPPDATA")
	if configDir == "" {
		var err error
		configDir, err = os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("locate Splixo service settings: %w", err)
		}
	}
	return filepath.Join(configDir, "Ethify", "active-dashboard-address"), nil
}

func readEthifyServiceAddress() (string, error) {
	path, err := ethifyServiceAddressPath()
	if err != nil {
		return "", err
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	address := strings.TrimSpace(string(content))
	if !validEthifyServiceAddress(address) {
		return "", errors.New("saved Splixo service address is invalid")
	}
	return address, nil
}

func writeEthifyServiceAddress(address string) error {
	if !validEthifyServiceAddress(address) {
		return errors.New("the Splixo service address must use a loopback IP and valid port")
	}
	path, err := ethifyServiceAddressPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("create Splixo service settings folder: %w", err)
	}
	file, err := os.CreateTemp(filepath.Dir(path), "active-dashboard-*")
	if err != nil {
		return fmt.Errorf("create Splixo service address file: %w", err)
	}
	tempPath := file.Name()
	if _, err := file.WriteString(address); err != nil {
		_ = file.Close()
		_ = os.Remove(tempPath)
		return fmt.Errorf("write Splixo service address: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("close Splixo service address file: %w", err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		_ = os.Remove(tempPath)
		return fmt.Errorf("activate Splixo service address: %w", err)
	}
	return nil
}

func validEthifyServiceAddress(address string) bool {
	host, portValue, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	port, err := strconv.Atoi(portValue)
	return ip != nil && ip.IsLoopback() && err == nil && port > 0 && port <= 65535
}

func ethifyServiceElevated(client *http.Client, serviceURL string) bool {
	response, err := client.Get(serviceURL + "/api/local-router")
	if err != nil {
		return false
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			log.Printf("[Splixo] Close router-status response: %v", err)
		}
	}()
	if response.StatusCode != http.StatusOK {
		return false
	}
	var status struct {
		Elevated bool `json:"elevated"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&status); err != nil {
		return false
	}
	return status.Elevated
}

func ethifyDashboardURL(address string) string {
	return "http://" + address
}

func availableEthifyAddress() (string, error) {
	var lastErr error
	for port := ethifyDashboardPortFirst; port <= ethifyDashboardPortLast; port++ {
		address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
		listener, err := net.Listen("tcp4", address)
		if err != nil {
			lastErr = err
			continue
		}
		if err := listener.Close(); err != nil {
			return "", fmt.Errorf("release local Splixo port: %w", err)
		}
		return address, nil
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("find a local Splixo port: %w", errors.Join(lastErr, err))
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		return "", fmt.Errorf("release local Splixo port: %w", err)
	}
	return address, nil
}

func ethifyServiceReady(client *http.Client, serviceURL, extensionID string) bool {
	response, err := client.Get(serviceURL + "/api/browser-integration")
	if err != nil {
		return false
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			log.Printf("[Splixo] Close browser-integration response: %v", err)
		}
	}()
	if response.StatusCode != http.StatusOK {
		return false
	}
	var status struct {
		Supported    bool     `json:"supported"`
		Registered   bool     `json:"registered"`
		ExtensionID  string   `json:"extensionId"`
		ExtensionIDs []string `json:"extensionIds"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&status); err != nil {
		return false
	}
	if !status.Supported || !status.Registered {
		return false
	}
	if status.ExtensionID == extensionID {
		return true
	}
	for _, registeredID := range status.ExtensionIDs {
		if registeredID == extensionID {
			return true
		}
	}
	return false
}
