package platform

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}
type Chat struct {
	Model    string    `json:"model"`
	Messages []Message `json:"messages"`
	Stream   bool      `json:"stream"`
}
type Registration struct {
	ID        string `json:"id"`
	Model     string `json:"model"`
	URL       string `json:"url"`
	Streaming bool   `json:"streaming,omitempty"`
	Backend   string `json:"backend,omitempty"`
	ServiceMS int    `json:"service_ms,omitempty"`
}

func reply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}
func problem(w http.ResponseWriter, status int, msg string) {
	reply(w, status, map[string]any{"error": map[string]string{"message": msg, "request_id": w.Header().Get("X-Request-ID")}})
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		problem(w, 400, "invalid JSON or unsupported field")
		return false
	}
	return true
}
func readChat(w http.ResponseWriter, r *http.Request) (Chat, bool) {
	var c Chat
	if !decode(w, r, &c) {
		return c, false
	}
	if strings.TrimSpace(c.Model) == "" || len(c.Messages) == 0 {
		problem(w, 400, "model and messages required")
		return c, false
	}
	for _, m := range c.Messages {
		if (m.Role != "user" && m.Role != "system" && m.Role != "assistant") || m.Content == "" {
			problem(w, 400, "invalid message")
			return c, false
		}
	}
	return c, true
}
