package platform

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"net/http"
)

type telemetry struct {
	registry                     *prometheus.Registry
	requests, events, rejections *prometheus.CounterVec
	latency, wait                prometheus.Histogram
	work                         *prometheus.HistogramVec
	streams, depth               prometheus.Gauge
	ready, age, active           *prometheus.GaugeVec
}

func newTelemetry() *telemetry {
	registry := prometheus.NewRegistry()
	f := promauto.With(registry)
	counter := func(name, help, label string) *prometheus.CounterVec {
		return f.NewCounterVec(prometheus.CounterOpts{Name: name, Help: help}, []string{label})
	}
	gauge := func(name, help string) *prometheus.GaugeVec {
		return f.NewGaugeVec(prometheus.GaugeOpts{Name: name, Help: help}, []string{"worker"})
	}
	hist := func(name, help string) prometheus.HistogramOpts {
		return prometheus.HistogramOpts{Name: name, Help: help, Buckets: []float64{.001, .005, .01, .025, .05, .1, .25, .5, 1, 2, 5, 10, 30, 60, 120, 300}}
	}
	return &telemetry{registry: registry, requests: counter("inference_requests_total", "Completed chat handlers by outcome.", "outcome"), events: f.NewCounterVec(prometheus.CounterOpts{Name: "inference_worker_events_total", Help: "Health transitions."}, []string{"worker", "event"}), rejections: counter("inference_admission_rejections_total", "Queue admission failures.", "reason"), latency: f.NewHistogram(hist("inference_request_seconds", "Chat handler duration.")), wait: f.NewHistogram(hist("inference_queue_wait_seconds", "Queue wait for dispatched and abandoned requests.")), work: f.NewHistogramVec(hist("inference_worker_seconds", "Duration of dispatched work including response forwarding."), []string{"worker"}), streams: f.NewGauge(prometheus.GaugeOpts{Name: "inference_active_streams", Help: "Open upstream event streams."}), depth: f.NewGauge(prometheus.GaugeOpts{Name: "inference_queue_depth", Help: "Currently waiting requests."}), ready: gauge("inference_worker_ready", "One for a ready worker."), age: gauge("inference_worker_heartbeat_age_seconds", "Seconds since last successful heartbeat."), active: gauge("inference_worker_in_flight", "Currently assigned requests.")}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
