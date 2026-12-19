//go:build windows

package client

import "testing"

func TestParseCloudflareWARPStatus(t *testing.T) {
	tests := []struct {
		name           string
		output         string
		wantConnected  bool
		wantConnecting bool
		wantKnown      bool
	}{
		{
			name:          "connected",
			output:        "Status update: Connected\nNetwork: healthy",
			wantConnected: true,
			wantKnown:     true,
		},
		{
			name:           "connecting",
			output:         "Status update: Connecting\nReason: Initializing tunnel interface",
			wantConnecting: true,
			wantKnown:      true,
		},
		{
			name:      "disconnected",
			output:    "Status update: Disconnected\nReason: Settings Changed",
			wantKnown: true,
		},
		{
			name:   "unknown",
			output: "Cloudflare WARP status unavailable",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			connected, connecting, known := parseCloudflareWARPStatus(test.output)
			if connected != test.wantConnected {
				t.Fatalf("connected = %t, want %t", connected, test.wantConnected)
			}
			if connecting != test.wantConnecting {
				t.Fatalf("connecting = %t, want %t", connecting, test.wantConnecting)
			}
			if known != test.wantKnown {
				t.Fatalf("known = %t, want %t", known, test.wantKnown)
			}
		})
	}
}
