// Compare schedulers using identical closed-loop workloads over loopback HTTP.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"inference.local/platform/internal/platform"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const clients = 12
const perClient = 20

func compare(strategy string) error {
	limits := platform.DefaultAdmission()
	limits.Strategy = strategy
	g := httptest.NewServer(platform.BoundedGateway(context.Background(), time.Hour, 2, 0, limits))
	defer g.Close()
	var counts [2]atomic.Int64
	for index, ms := range []int{10, 50} {
		handler := platform.Worker("mock", time.Duration(ms)*time.Millisecond, 0)
		worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/internal/v1/inference" {
				counts[index].Add(1)
			}
			handler.ServeHTTP(w, r)
		}))
		defer worker.Close()
		body, _ := json.Marshal(platform.Registration{ID: fmt.Sprint(index), Model: "mock", URL: worker.URL, ServiceMS: ms})
		res, err := http.Post(g.URL+"/internal/v1/workers", "application/json", bytes.NewReader(body))
		if err != nil {
			return err
		}
		res.Body.Close()
		if res.StatusCode != 204 {
			return fmt.Errorf("registration: %s", res.Status)
		}
	}
	n := clients * perClient
	latencies := make([]float64, n)
	waits := make([]int64, n)
	var failures atomic.Int64
	var group sync.WaitGroup
	start := time.Now()
	for client := 0; client < clients; client++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for j := 0; j < perClient; j++ {
				index := client*perClient + j
				begin := time.Now()
				res, err := http.Post(g.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"model":"mock","messages":[{"role":"user","content":"hello"}]}`))
				if err == nil {
					_, err = io.Copy(io.Discard, res.Body)
					res.Body.Close()
					waits[index], _ = strconv.ParseInt(res.Header.Get("X-Queue-Wait-Us"), 10, 64)
				}
				if err != nil || res.StatusCode != 200 {
					failures.Add(1)
				}
				latencies[index] = float64(time.Since(begin).Microseconds()) / 1000
			}
		}()
	}
	group.Wait()
	duration := time.Since(start).Seconds()
	slices.Sort(latencies)
	var total int64
	for _, wait := range waits {
		total += wait
	}
	fmt.Printf("%s,%.3f,%.1f,%.2f,%.2f,%.2f,%.2f,%d,%d,%.2f\n", strategy, duration, float64(n)/duration, latencies[(n*50+99)/100-1], latencies[(n*95+99)/100-1], latencies[(n*99+99)/100-1], float64(total)/float64(n)/1000, counts[0].Load(), counts[1].Load(), 100*float64(failures.Load())/float64(n))
	return nil
}
func main() {
	log.SetOutput(io.Discard)
	fmt.Println("scheduler,seconds,requests_per_second,p50_ms,p95_ms,p99_ms,mean_queue_ms,fast_requests,slow_requests,error_pct")
	for _, s := range []string{"round-robin", "least-in-flight", "estimated-load"} {
		if err := compare(s); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}
