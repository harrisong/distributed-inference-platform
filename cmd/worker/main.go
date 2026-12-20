package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"inference.local/platform/internal/platform"
	"log"
	"net"
	"net/http"
	"net/url"
	"time"
)

func main() {
	addr := flag.String("listen", "127.0.0.1:8081", "listen and advertise address")
	id := flag.String("id", "worker-1", "unique worker ID")
	advertise := flag.String("advertise", "", "worker origin reachable from gateway")
	model := flag.String("model", "mock", "served model")
	gateway := flag.String("gateway", "http://127.0.0.1:8080", "gateway origin")
	delay := flag.Duration("latency", 0, "response delay")
	estimate := flag.Int("service-ms", 0, "estimated service time in milliseconds (0 uses gateway default)")
	fail := flag.Uint64("fail-every", 0, "fail every Nth request (0 disables)")
	flag.Parse()
	if *delay < 0 {
		log.Fatal("latency must be nonnegative")
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	go func() { log.Fatal(http.Serve(ln, platform.Worker(*model, *delay, *fail))) }()
	if *advertise == "" {
		*advertise = "http://" + ln.Addr().String()
	}
	body, _ := json.Marshal(platform.Registration{ID: *id, Model: *model, URL: *advertise, Streaming: true, ServiceMS: *estimate})
	client := http.Client{Timeout: 5 * time.Second}
	res, err := client.Post(*gateway+"/internal/v1/workers", "application/json", bytes.NewReader(body))
	if err != nil {
		log.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 204 {
		log.Fatal(res.Status)
	}
	log.Printf("registered %s", *id)
	for range time.Tick(3 * time.Second) {
		res, err := client.Post(*gateway+"/internal/v1/workers/"+url.PathEscape(*id)+"/heartbeat", "application/json", nil)
		if err != nil {
			log.Print(err)
			continue
		}
		res.Body.Close()
		if res.StatusCode == 404 {
			res, err = client.Post(*gateway+"/internal/v1/workers", "application/json", bytes.NewReader(body))
			if err != nil {
				log.Print(err)
				continue
			}
			res.Body.Close()
		}
		if res.StatusCode != 204 {
			log.Printf("heartbeat/registration: %s", res.Status)
		}
	}
}
