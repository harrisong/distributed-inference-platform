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
	var mu sync.Mutex
	var workers []Registration
	next := map[string]uint64{}
	var sequence atomic.Uint64
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if len(workers) == 0 {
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
		mu.Lock()
		defer mu.Unlock()
		for i, old := range workers {
			if old.ID == reg.ID {
				workers[i] = reg
				w.WriteHeader(204)
				return
			}
		}
		workers = append(workers, reg)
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
		var matches []Registration
		known := false
		for _, reg := range workers {
			if reg.Model == c.Model {
				known = true
				if !c.Stream || reg.Streaming {
					matches = append(matches, reg)
				}
			}
		}
		if len(matches) == 0 {
			empty := len(workers) == 0
			mu.Unlock()
			if known {
				problem(w, 503, "no streaming worker")
			} else if empty {
				problem(w, 503, "no workers registered")
			} else {
				problem(w, 404, "unknown model")
			}
			return
		}
		target := matches[next[c.Model]%uint64(len(matches))]
		next[c.Model]++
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
