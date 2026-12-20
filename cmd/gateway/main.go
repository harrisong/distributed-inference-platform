package main

import (
	"flag"
	"inference.local/platform/internal/platform"
	"log"
	"net/http"
)

func main() {
	addr := flag.String("listen", "127.0.0.1:8080", "listen address")
	flag.Parse()
	log.Fatal(http.ListenAndServe(*addr, platform.Gateway()))
}
