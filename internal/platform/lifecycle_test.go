package platform

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLifecycle(t *testing.T) {
	var healthy atomic.Bool
	healthy.Store(true)
	started := make(chan struct{})
	release := make(chan struct{})
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" {
			if !healthy.Load() {
				w.WriteHeader(503)
			}
			return
		}
		close(started)
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Write([]byte(`{}`))
	}))
	defer worker.Close()
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gateway := LifecycleGateway(ctx, 200*time.Millisecond, 2, 10*time.Millisecond)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		gateway.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	base := "/internal/v1/workers"
	body, _ := json.Marshal(Registration{ID: "w", Model: "mock", URL: worker.URL})
	if call("POST", base, string(body)).Code != 204 {
		t.Fatal("registration failed")
	}
	time.Sleep(220 * time.Millisecond)
	status := func(state string, ready int) {
		t.Helper()
		var s struct {
			Ready, Shortfall int
			Workers          []member
		}
		if err := json.Unmarshal(call("GET", base, "").Body.Bytes(), &s); err != nil || len(s.Workers) != 1 || s.Workers[0].State != state || s.Ready != ready || s.Shortfall != 2-ready {
			t.Fatalf("unexpected registry: %+v", s)
		}
	}
	status("UNHEALTHY", 0)
	if call("POST", "/v1/chat/completions", chat).Code != 503 {
		t.Fatal("stale worker selected")
	}
	healthy.Store(false)
	if call("POST", base+"/w/heartbeat", "").Code != 503 {
		t.Fatal("failed readiness accepted")
	}
	healthy.Store(true)
	if call("POST", base+"/w/heartbeat", "").Code != 204 {
		t.Fatal("recovery failed")
	}
	status("READY", 1)
	done := make(chan int, 1)
	go func() { done <- call("POST", "/v1/chat/completions", chat).Code }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("recovered worker not selected")
	}
	call("POST", base+"/w/drain", "")
	status("DRAINING", 0)
	if call("POST", "/v1/chat/completions", chat).Code != 503 {
		t.Fatal("draining worker selected")
	}
	release <- struct{}{}
	if <-done != 200 {
		t.Fatal("active request interrupted")
	}
	call("POST", base+"/w/heartbeat", "")
	status("STOPPED", 0)
}
