package client

import (
	"encoding/json"
	"net/http"
)

type youtubeProbeRequest struct {
	URL string `json:"url"`
}

type youtubeEnqueueRequest struct {
	URL             string `json:"url"`
	FormatID        string `json:"formatId"`
	OutputDirectory string `json:"outputDirectory"`
}

func (u *UIServer) handleYouTubeFormats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var request youtubeProbeRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid YouTube probe request: "+err.Error())
		return
	}
	probe, err := u.youtube.Probe(r.Context(), request.URL)
	if err != nil {
		writeYouTubeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(probe)
}

func (u *UIServer) handleYouTubeDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var request youtubeEnqueueRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid YouTube download request: "+err.Error())
		return
	}
	job, err := u.youtube.Enqueue(r.Context(), request.URL, request.FormatID, request.OutputDirectory)
	if err != nil {
		writeYouTubeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(job)
}

func (u *UIServer) handleYouTubeJobs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(u.youtube.Jobs())
}

func (u *UIServer) handleYouTubeHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(u.youtube.History())
}

func (u *UIServer) handleYouTubeCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var request struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid YouTube cancel request: "+err.Error())
		return
	}
	if err := u.youtube.Cancel(request.ID); err != nil {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"state": "cancelling"})
}

func (u *UIServer) handleYouTubeResume(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var request struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid YouTube resume request: "+err.Error())
		return
	}
	job, err := u.youtube.Resume(r.Context(), request.ID)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(job)
}

func writeYouTubeError(w http.ResponseWriter, err error) {
	if youtubeErr, ok := err.(*YouTubeError); ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"error":  youtubeErr.Msg,
			"reason": youtubeErr.Reason,
		})
		return
	}
	writeJSONError(w, http.StatusBadRequest, err.Error())
}

