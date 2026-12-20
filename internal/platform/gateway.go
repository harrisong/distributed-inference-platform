package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"
)

func Gateway() http.Handler {
	return LifecycleGateway(context.Background(), 15*time.Second, 1, 0)
}

type member struct {
	Registration
	State    string    `json:"state"`
	LastSeen time.Time `json:"last_heartbeat"`
	Active   int       `json:"in_flight"`
}

func LifecycleGateway(ctx context.Context, timeout time.Duration, desired int, interval time.Duration) http.Handler {
	var mu sync.Mutex
	var workers []*member
	refresh := func() int {
		ready := 0
		for _, m := range workers {
			if m.State == "READY" && time.Since(m.LastSeen) >= timeout {
				m.State = "UNHEALTHY"
			}
			if m.State == "READY" {
				ready++
			}
		}
		return ready
	}
	if interval > 0 {
		go func() {
			tick := time.NewTicker(interval)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
					mu.Lock()
					refresh()
					mu.Unlock()
				}
			}
		}()
	}
	next := map[string]uint64{}
	var sequence atomic.Uint64
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /internal/v1/workers", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		ready := refresh()
		reply(w, 200, map[string]any{"desired": desired, "ready": ready, "shortfall": max(0, desired-ready), "workers": workers})
	})
	probe := func(r *http.Request, reg Registration) bool {
		path := "/readyz"
		if reg.Backend == "vllm" {
			path = "/health"
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, "GET", reg.URL+path, nil)
		if err != nil {
			return false
		}
		res, err := client.Do(req)
		if err != nil {
			return false
		}
		defer res.Body.Close()
		return res.StatusCode >= 200 && res.StatusCode < 300
	}
	mux.HandleFunc("POST /internal/v1/workers/{id}/{action}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		refresh()
		var m *member
		for _, item := range workers {
			if item.ID == r.PathValue("id") {
				m = item
				break
			}
		}
		if m == nil {
			mu.Unlock()
			problem(w, 404, "unknown worker")
			return
		}
		switch r.PathValue("action") {
		case "drain":
			m.State = "DRAINING"
			if m.Active == 0 {
				m.State = "STOPPED"
			}
			mu.Unlock()
			w.WriteHeader(204)
		case "heartbeat":
			if m.State == "STOPPED" || m.State == "DRAINING" {
				mu.Unlock()
				w.WriteHeader(204)
				return
			}
			if m.State != "READY" {
				m.State = "RECOVERING"
			}
			reg := m.Registration
			mu.Unlock()
			ok := probe(r, reg)
			mu.Lock()
			defer mu.Unlock()
			if m.State != "STOPPED" && m.State != "DRAINING" {
				if !ok {
					m.State = "UNHEALTHY"
					problem(w, 503, "readiness failed")
					return
				}
				m.LastSeen = time.Now()
				m.State = "READY"
			}
			w.WriteHeader(204)
		default:
			mu.Unlock()
			http.NotFound(w, r)
		}
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if refresh() == 0 {
			problem(w, 503, "no workers registered")
			return
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /internal/v1/workers", func(w http.ResponseWriter, r *http.Request) {
		var reg Registration
		if !decode(w, r, &reg) {
			return
		}
		u, err := url.Parse(reg.URL)
		if reg.Backend != "" && reg.Backend != "vllm" {
			problem(w, 400, "unknown backend")
			return
		}
		if err != nil || u.Scheme != "http" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || reg.ID == "" || reg.Model == "" {
			problem(w, 400, "invalid registration")
			return
		}
		if !probe(r, reg) {
			problem(w, 503, "readiness failed")
			return
		}
		entry := &member{Registration: reg, State: "READY", LastSeen: time.Now()}
		mu.Lock()
		defer mu.Unlock()
		for i, old := range workers {
			if old.ID == reg.ID {
				if old.Active > 0 {
					problem(w, 409, "worker has active requests")
					return
				}
				workers[i] = entry
				w.WriteHeader(204)
				return
			}
		}
		workers = append(workers, entry)
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		id := fmt.Sprintf("req-%d", sequence.Add(1))
		w.Header().Set("X-Request-ID", id)
		c, ok := readChat(w, r)
		if !ok {
			return
		}
		mu.Lock()
		refresh()
		var matches []*member
		known := false
		for _, reg := range workers {
			if reg.Model == c.Model {
				known = true
				if reg.State == "READY" && (!c.Stream || reg.Streaming) {
					matches = append(matches, reg)
				}
			}
		}
		if len(matches) == 0 {
			empty := len(workers) == 0
			mu.Unlock()
			if known {
				problem(w, 503, "no ready compatible worker")
			} else if empty {
				problem(w, 503, "no workers registered")
			} else {
				problem(w, 404, "unknown model")
			}
			return
		}
		target := matches[next[c.Model]%uint64(len(matches))]
		next[c.Model]++
		target.Active++
		defer func() {
			mu.Lock()
			defer mu.Unlock()
			target.Active--
			if target.Active == 0 && target.State == "DRAINING" {
				target.State = "STOPPED"
			}
		}()
		mu.Unlock()
		log.Printf("request_id=%s worker=%s", id, target.ID)
		body, _ := json.Marshal(c)
		path := "/internal/v1/inference"
		if target.Backend == "vllm" {
			path = "/v1/chat/completions"
		}
		req, err := http.NewRequestWithContext(r.Context(), "POST", target.URL+path, bytes.NewReader(body))
		if err != nil {
			problem(w, 502, "invalid worker endpoint")
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Request-ID", id)
		upstream := client
		if c.Stream || target.Backend == "vllm" {
			extended := *client
			extended.Timeout = 5 * time.Minute
			upstream = &extended
		}
		res, err := upstream.Do(req)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				problem(w, 504, "worker timeout")
			} else {
				problem(w, 502, "worker unavailable")
			}
			return
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			problem(w, 502, "worker inference failed")
			return
		}
		if c.Stream {
			media, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
			if media != "text/event-stream" {
				problem(w, 502, "expected event stream")
				return
			}
			w.Header().Set("Content-Type", media)
			w.Header().Set("Cache-Control", "no-cache")
			ctrl := http.NewResponseController(w)
			buf := make([]byte, 8192)
			for {
				n, err := res.Body.Read(buf)
				if n > 0 {
					if _, e := w.Write(buf[:n]); e != nil {
						return
					}
					if ctrl.Flush() != nil {
						return
					}
				}
				if err != nil {
					return
				}
			}
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, 2<<20))
		if err != nil || !json.Valid(data) {
			problem(w, 502, "invalid worker response")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(data)
	})
	return mux
}
