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
	flag.Parse()
	if *timeout <= 0 || *desired < 0 {
		log.Fatal("invalid lifecycle configuration")
	}
	log.Fatal(http.ListenAndServe(*addr, platform.LifecycleGateway(context.Background(), *timeout, *desired, time.Second)))
}
