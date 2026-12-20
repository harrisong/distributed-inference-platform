package platform

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"
)

func Worker(model string, latency time.Duration, failEvery uint64) http.Handler {
	var count atomic.Uint64
	mux := http.NewServeMux()
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	mux.HandleFunc("POST /internal/v1/inference", func(w http.ResponseWriter, r *http.Request) {
		c, ok := readChat(w, r)
		if !ok {
			return
		}
		if c.Model != model {
			problem(w, 404, "unknown model")
			return
		}
		n := count.Add(1)
		timer := time.NewTimer(latency)
		defer timer.Stop()
		select {
		case <-r.Context().Done():
			return
		case <-timer.C:
		}
		if failEvery > 0 && n%failEvery == 0 {
			problem(w, 500, "injected failure")
			return
		}
		if c.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			created := time.Now().Unix()
			for i, delta := range []map[string]string{{"role": "assistant"}, {"content": "mock: "}, {"content": c.Messages[len(c.Messages)-1].Content}, {}} {
				var finish any
				if i == 3 {
					finish = "stop"
				}
				data, _ := json.Marshal(map[string]any{"id": "chatcmpl-" + r.Header.Get("X-Request-ID"), "object": "chat.completion.chunk", "created": created, "model": model, "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
				if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
					return
				}
				if http.NewResponseController(w).Flush() != nil {
					return
				}
			}
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		reply(w, 200, map[string]any{"id": "chatcmpl-" + r.Header.Get("X-Request-ID"), "object": "chat.completion", "created": time.Now().Unix(), "model": model, "choices": []any{map[string]any{"index": 0, "message": Message{"assistant", "mock: " + c.Messages[len(c.Messages)-1].Content}, "finish_reason": "stop"}}})
	})
	return mux
}
