package localapi

import (
	"encoding/json"
	"net/http"
	"strconv"
)

type statusResponse struct {
	Status string `json:"status"`
}

type eventResponse struct {
	Status    string `json:"status"`
	Duplicate bool   `json:"duplicate"`
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, statusResponse{Status: "ok"})
}

func (s *Server) handleReadyz(w http.ResponseWriter, _ *http.Request) {
	if s == nil || s.auth == nil || s.gateway == nil {
		writeJSON(w, http.StatusServiceUnavailable, statusResponse{Status: "unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, statusResponse{Status: "ready"})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeStatus(w http.ResponseWriter, status int, name string) {
	writeJSON(w, status, statusResponse{Status: name})
}

func writeRateLimited(w http.ResponseWriter, retryAfterSeconds int) {
	if retryAfterSeconds < 1 {
		retryAfterSeconds = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds))
	writeStatus(w, http.StatusTooManyRequests, "rate_limited")
}
