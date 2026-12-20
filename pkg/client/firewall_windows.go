//go:build windows

package client

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
)

var splixoFirewallRules = []struct {
	name      string
	direction string
}{
	{name: "Splixo Firewall - Inbound", direction: "in"},
	{name: "Splixo Firewall - Outbound", direction: "out"},
}

var legacySplixoFirewallRuleNames = []string{
	"Splixo Legacy Firewall - Inbound",
	"Splixo Legacy Firewall - Outbound",
}

func RequestWindowsFirewallSetup() (string, error) {
	if isProcessElevated() {
		if err := InstallWindowsFirewallRules(); err != nil {
			return "", err
		}
		return "Splixo inbound and outbound firewall rules are installed.", nil
	}
	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("locate Splixo executable: %w", err)
	}
	if err := runAsAdministrator(executable, "--firewall-setup"); err != nil {
		return "", err
	}
	return "Windows elevation prompt started. Approve it to add Splixo's inbound and outbound firewall rules.", nil
}

func InstallWindowsFirewallRules() error {
	if !isProcessElevated() {
		return fmt.Errorf("administrator permission is required to add Splixo firewall rules")
	}
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate Splixo executable: %w", err)
	}
	systemRoot := os.Getenv("SystemRoot")
	if systemRoot == "" {
		return fmt.Errorf("locate Windows System32: SystemRoot is not set")
	}
	netsh := filepath.Join(systemRoot, "System32", "netsh.exe")
	for _, name := range legacySplixoFirewallRuleNames {
		output, err := execHidden(netsh, "advfirewall", "firewall", "delete", "rule", "name="+name).CombinedOutput()
		if err != nil && !isMissingFirewallRule(output) {
			return fmt.Errorf("remove legacy firewall rule %q: %w", name, err)
		}
	}
	for _, rule := range splixoFirewallRules {
		args := []string{
			"advfirewall", "firewall", "add", "rule",
			"name=" + rule.name,
			"dir=" + rule.direction,
			"action=allow",
			"program=" + executable,
			"enable=yes",
			"profile=any",
		}
		output, err := execHidden(netsh, args...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("add %s firewall rule: %w: %s", rule.direction, err, output)
		}
	}
	return nil
}

func isMissingFirewallRule(output []byte) bool {
	return bytes.Contains(output, []byte("No rules match the specified criteria."))
}
