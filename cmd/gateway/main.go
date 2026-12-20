package main

import (
	"context"
	"flag"
	"inference.local/platform/internal/platform"
	"log"
	"net/http"
	"time"
)

func main() {
	addr := flag.String("listen", "127.0.0.1:8080", "listen address")
	timeout := flag.Duration("heartbeat-timeout", 15*time.Second, "maximum heartbeat age")
	desired := flag.Int("desired-workers", 1, "desired ready worker count")
	limits := platform.DefaultAdmission()
	flag.IntVar(&limits.Concurrency, "worker-concurrency", limits.Concurrency, "maximum simultaneous requests per worker")
	flag.IntVar(&limits.Queue, "queue-capacity", limits.Queue, "maximum waiting requests")
	flag.DurationVar(&limits.Wait, "queue-wait", limits.Wait, "maximum time waiting for capacity")
	flag.DurationVar(&limits.Deadline, "request-deadline", limits.Deadline, "maximum queue plus upstream duration")
	flag.Parse()
	if *timeout <= 0 || *desired < 0 || limits.Concurrency < 1 || limits.Queue < 0 || limits.Wait <= 0 || limits.Deadline <= 0 {
		log.Fatal("invalid lifecycle configuration")
	}
	log.Fatal(http.ListenAndServe(*addr, platform.BoundedGateway(context.Background(), *timeout, *desired, time.Second, limits)))
}
