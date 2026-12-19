package client

import (
	"encoding/json"
	"net/http"
)

func (u *UIServer) handleNetworkBindingStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	status, err := cloudflareWARPStatus()
	if err != nil {
		status.CheckError = err.Error()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(status)
}
