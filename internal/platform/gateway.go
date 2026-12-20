package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"strconv"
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
	return BoundedGateway(ctx, timeout, desired, interval, DefaultAdmission())
}

type Admission struct {
	Strategy           string
	Concurrency, Queue int
	Wait, Deadline     time.Duration
}

func DefaultAdmission() Admission {
	return Admission{Concurrency: 4, Queue: 32, Wait: 2 * time.Second, Deadline: 5 * time.Minute}
}

func BoundedGateway(ctx context.Context, timeout time.Duration, desired int, interval time.Duration, limits Admission) http.Handler {
	var mu sync.Mutex
	m := newTelemetry()
	events := m.events
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	changed := make(chan struct{})
	notify := func() { close(changed); changed = make(chan struct{}) }
	queued, rejected, expired := 0, 0, 0
	modelQueue := map[string]int{}
	var workers []*member
	refresh := func() int {
		ready := 0
		for _, m := range workers {
			if m.State == "READY" && time.Since(m.LastSeen) >= timeout {
				m.State = "UNHEALTHY"
				events.WithLabelValues(m.ID, "unhealthy").Inc()
				notify()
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
	scrape := promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		refresh()
		m.depth.Set(float64(queued))
		for _, worker := range workers {
			ready := 0.
			if worker.State == "READY" {
				ready = 1
			}
			m.ready.WithLabelValues(worker.ID).Set(ready)
			m.age.WithLabelValues(worker.ID).Set(time.Since(worker.LastSeen).Seconds())
			m.active.WithLabelValues(worker.ID).Set(float64(worker.Active))
		}
		mu.Unlock()
		scrape.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /internal/v1/workers", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		ready := refresh()
		reply(w, 200, map[string]any{"desired": desired, "ready": ready, "shortfall": max(0, desired-ready), "workers": workers, "queue_depth": queued, "queue_full_total": rejected, "queue_timeout_total": expired})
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
			notify()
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
			recovering := m.State != "READY"
			if recovering {
				m.State = "RECOVERING"
			}
			reg := m.Registration
			mu.Unlock()
			ok := probe(r, reg)
			mu.Lock()
			defer mu.Unlock()
			if m.State != "STOPPED" && m.State != "DRAINING" {
				notify()
				if !ok {
					if !recovering && m.State == "READY" {
						events.WithLabelValues(m.ID, "unhealthy").Inc()
					}
					m.State = "UNHEALTHY"
					problem(w, 503, "readiness failed")
					return
				}
				m.LastSeen = time.Now()
				if m.State == "RECOVERING" {
					events.WithLabelValues(m.ID, "recovered").Inc()
				}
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
		if reg.ServiceMS < 0 || reg.ServiceMS > 86400000 {
			problem(w, 400, "invalid service_ms")
			return
		}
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
		defer notify()
		// Notify waiters while still holding the registry lock.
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
		started := time.Now()
		record := &statusWriter{w, 200}
		w = record
		workerID := ""
		outcome := ""
		defer func() {
			if r.Context().Err() != nil {
				outcome = "client_cancelled"
			}
			if outcome == "" {
				outcome = strconv.Itoa(record.status)
			}
			elapsed := time.Since(started)
			m.requests.WithLabelValues(outcome).Inc()
			m.latency.Observe(elapsed.Seconds())
			logger.Info("chat completed", "request_id", id, "worker", workerID, "outcome", outcome, "duration_ms", elapsed.Milliseconds())
		}()
		w.Header().Set("X-Request-ID", id)
		c, ok := readChat(w, r)
		if !ok {
			return
		}
		requestCtx, cancel := context.WithTimeout(r.Context(), limits.Deadline)
		defer cancel()
		waitCtx, endWait := context.WithTimeout(requestCtx, limits.Wait)
		defer endWait()
		var target *member
		waiting := false
		var queueStart time.Time
		var queueEnd time.Time
		defer func() {
			if !queueStart.IsZero() {
				if queueEnd.IsZero() {
					queueEnd = time.Now()
				}
				m.wait.Observe(queueEnd.Sub(queueStart).Seconds())
			} else if workerID != "" {
				m.wait.Observe(0)
			}
		}()
		mu.Lock()
		for {
			if requestCtx.Err() != nil || (waiting && waitCtx.Err() != nil) {
				if waiting {
					queued--
					modelQueue[c.Model]--
					if requestCtx.Err() == nil {
						expired++
						m.rejections.WithLabelValues("wait_expired").Inc()
					}
				}
				mu.Unlock()
				if requestCtx.Err() == nil {
					problem(w, 429, "queue wait expired")
				} else if errors.Is(requestCtx.Err(), context.DeadlineExceeded) {
					problem(w, 504, "request deadline exceeded")
				}
				return
			}
			refresh()
			var matches []*member
			compatible := false
			known := false
			for _, reg := range workers {
				if reg.Model == c.Model {
					known = true
					if reg.State == "READY" && (!c.Stream || reg.Streaming) {
						compatible = true
						if reg.Active < limits.Concurrency {
							matches = append(matches, reg)
						}
					}
				}
			}
			if !compatible {
				if waiting {
					queued--
					modelQueue[c.Model]--
				}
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
			if len(matches) == 0 {
				if !waiting {
					if queued >= limits.Queue {
						rejected++
						m.rejections.WithLabelValues("queue_full").Inc()
						mu.Unlock()
						problem(w, 429, "queue full")
						return
					}
					queued++
					modelQueue[c.Model]++
					queueStart = time.Now()
					waiting = true
				}
				wake := changed
				mu.Unlock()
				select {
				case <-wake:
				case <-waitCtx.Done():
				}
				mu.Lock()
				continue
			}
			if waiting {
				queued--
				modelQueue[c.Model]--
			}
			target = selectWorker(matches, next[c.Model], limits.Strategy, modelQueue[c.Model])
			if waiting {
				w.Header().Set("X-Queue-Wait-Us", fmt.Sprint(time.Since(queueStart).Microseconds()))
				queueEnd = time.Now()
			} else {
				w.Header().Set("X-Queue-Wait-Us", "0")
			}
			next[c.Model]++
			target.Active++
			break
		}
		mu.Unlock()
		defer func() {
			mu.Lock()
			defer mu.Unlock()
			target.Active--
			notify()
			if target.Active == 0 && target.State == "DRAINING" {
				target.State = "STOPPED"
			}
		}()
		workerID = target.ID
		assigned := time.Now()
		defer func() { m.work.WithLabelValues(workerID).Observe(time.Since(assigned).Seconds()) }()
		body, _ := json.Marshal(c)
		path := "/internal/v1/inference"
		if target.Backend == "vllm" {
			path = "/v1/chat/completions"
		}
		req, err := http.NewRequestWithContext(requestCtx, "POST", target.URL+path, bytes.NewReader(body))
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
			m.streams.Inc()
			defer m.streams.Dec()
			w.Header().Set("Cache-Control", "no-cache")
			ctrl := http.NewResponseController(w)
			deadline, _ := requestCtx.Deadline()
			_ = ctrl.SetWriteDeadline(deadline)
			defer ctrl.SetWriteDeadline(time.Time{})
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
					if err != io.EOF {
						outcome = "stream_error"
					}
					return
				}
			}
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, 2<<20))
		if errors.Is(err, context.DeadlineExceeded) {
			problem(w, 504, "worker timeout")
			return
		}
		if err != nil || !json.Valid(data) {
			problem(w, 502, "invalid worker response")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(data)
	})
	return mux
}
