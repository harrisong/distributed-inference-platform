package platform

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOverloadAndWorkerLoss(t *testing.T) {
	started := make(chan struct{})
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" {
			return
		}
		io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
	}))
	defer worker.Close()
	g := BoundedGateway(context.Background(), time.Minute, 1, 0, Admission{Concurrency: 1, Queue: 1, Wait: 250 * time.Millisecond, Deadline: time.Second})
	call := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		g.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	base := "/internal/v1/workers"
	path := "/v1/chat/completions"
	reg, _ := json.Marshal(Registration{ID: "w", Model: "mock", URL: worker.URL})
	if call("POST", base, string(reg)).Code != 204 {
		t.Fatal("register")
	}
	active := make(chan int, 1)
	go func() { active <- call("POST", path, chat).Code }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("not dispatched")
	}
	waiting := make(chan int, 1)
	go func() { waiting <- call("POST", path, chat).Code }()
	until := time.Now().Add(time.Second)
	for !strings.Contains(call("GET", base, "").Body.String(), `"queue_depth":1`) {
		if time.Now().After(until) {
			t.Fatal("not queued")
		}
		time.Sleep(time.Millisecond)
	}
	for i := 0; i < 20; i++ {
		res := call("POST", path, chat)
		if res.Code != 429 || !strings.Contains(res.Body.String(), "queue full") {
			t.Fatal(res.Code, res.Body.String())
		}
	}
	if <-waiting != 429 || <-active != 504 {
		t.Fatal("incorrect wait or request deadline")
	}
	worker.Close()
	if call("POST", path, chat).Code != 502 {
		t.Fatal("lost worker did not fail request")
	}
	stats := call("GET", base, "").Body.String()
	for _, want := range []string{`"queue_depth":0`, `"queue_timeout_total":1`, `"queue_full_total":20`, `"in_flight":0`} {
		if !strings.Contains(stats, want) {
			t.Fatalf("missing %s in %s", want, stats)
		}
	}
}
