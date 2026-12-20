package platform

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const chat = `{"model":"mock","messages":[{"role":"user","content":"hello"}]}`

func TestValidation(t *testing.T) {
	for _, body := range []string{`{}`, chat + chat, strings.Replace(chat, `"model"`, `"temperature":1,"model"`, 1)} {
		w := httptest.NewRecorder()
		Worker("mock", 0, 0).ServeHTTP(w, httptest.NewRequest("POST", "/internal/v1/inference", strings.NewReader(body)))
		if w.Code != 400 {
			t.Fatal(w.Code, body)
		}
	}
}
func TestEndToEnd(t *testing.T) {
	g := httptest.NewServer(Gateway())
	defer g.Close()
	post := func(path, body string, status int) []byte {
		t.Helper()
		res, err := http.Post(g.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != status {
			t.Fatalf("%s: %d %s (%v)", path, res.StatusCode, data, err)
		}
		return data
	}
	path := "/v1/chat/completions"
	post(path, chat, 503)
	for i, fail := range []uint64{0, 1} {
		w := httptest.NewServer(Worker("mock", 0, fail))
		defer w.Close()
		body, _ := json.Marshal(Registration{ID: fmt.Sprint(i), Model: "mock", URL: w.URL, Streaming: true})
		post("/internal/v1/workers", string(body), 204)
		post("/internal/v1/workers", string(body), 204)
	}
	post(path, strings.Replace(chat, "mock", "other", 1), 404)
	for _, status := range []int{200, 502, 200, 502} {
		data := post(path, chat, status)
		if status == 200 {
			var completion struct{ Choices []struct{ Message Message } }
			if json.Unmarshal(data, &completion) != nil || len(completion.Choices) != 1 || completion.Choices[0].Message != (Message{"assistant", "mock: hello"}) {
				t.Fatal(string(data))
			}
		}
	}
	stream := post(path, strings.Replace(chat, `"model"`, `"stream":true,"model"`, 1), 200)
	if !strings.Contains(string(stream), "chat.completion.chunk") || !strings.HasSuffix(string(stream), "data: [DONE]\n\n") {
		t.Fatal(string(stream))
	}
}

func TestVLLMStreamsBeforeCompletion(t *testing.T) {
	release := make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(200)
			return
		}
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer backend.Close()
	defer close(release)
	g := httptest.NewServer(Gateway())
	defer g.Close()
	client := http.Client{Timeout: 3 * time.Second}
	reg, _ := json.Marshal(Registration{ID: "gpu", Model: "mock", URL: backend.URL, Backend: "vllm", Streaming: true})
	res, err := client.Post(g.URL+"/internal/v1/workers", "application/json", strings.NewReader(string(reg)))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	res, err = client.Post(g.URL+"/v1/chat/completions", "application/json", strings.NewReader(strings.Replace(chat, `"model"`, `"stream":true,"model"`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	line, err := bufio.NewReader(res.Body).ReadString('\n')
	if err != nil || line != "data: first\n" {
		t.Fatalf("first event: %q, %v", line, err)
	}
}
