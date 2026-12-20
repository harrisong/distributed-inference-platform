# Prometheus metric reference

Prometheus **pulls** `/metrics` every five seconds from `gateway:8080` and `vllm:8000`. There is no metric allowlist in the [scrape configuration](../deploy/prometheus.yml): Prometheus stores what each reachable target exports. The gateway defines the 11 families below; vLLM defines its own exporter. Grafana queries a subset of both. Mock workers are measured by the gateway, not scraped separately.

## Gateway: what is measured and why

Labels shown here are application labels. Prometheus also attaches `job` and `instance`. Times are in seconds; counts refer to requests, streams, or transitions, not tokens. Definitions live in [`metrics.go`](../internal/platform/metrics.go); recording points are in [`gateway.go`](../internal/platform/gateway.go).

| Metric family | Type · labels | When it changes | Why collect it? |
|---|---|---|---|
| `inference_requests_total` | Counter · `outcome` | Once per completed chat handler, including rejected requests. Outcome is the HTTP status as a string, `client_cancelled`, or `stream_error` on a non-EOF upstream stream read failure. | Measures request rate and separates admission errors, backend failures and disconnects. It counts handler outcomes: a `200` is not proof that the answer was usable or that a stream ended with `[DONE]`. |
| `inference_request_seconds` | Histogram · none | Elapsed time from entering the chat handler until it returns, including validation, admission and response forwarding. | p50/p95/p99 expose slow requests that an average can hide. This is gateway time, not client round-trip time or model generation time. |
| `inference_queue_depth` | Gauge · none | Number of requests waiting for assignment, sampled at scrape time across all models. | Shows current pressure on the bounded queue. It excludes active requests; a brief burst can fit entirely between scrapes. |
| `inference_queue_wait_seconds` | Histogram · none | Records wait for dispatched or abandoned waiters; immediate dispatch records zero. An immediate rejection that never joined the queue contributes no sample. | Distinguishes slow admission from slow inference and captures waits that queue-depth snapshots miss. Its sample population differs from the request-duration histogram. |
| `inference_admission_rejections_total` | Counter · `reason` | `queue_full` when a busy gateway cannot enqueue a caller; `wait_expired` when an enqueued caller exceeds its queue-wait budget before the overall deadline. | Distinguishes lack of queue space from lack of timely worker capacity. These are gateway admission decisions, not backend-generated 429s or every possible failure to dispatch. |
| `inference_worker_in_flight` | Gauge · `worker` | At scrape time, number of slots assigned to a registered worker, including streams still being forwarded. | Compare with the per-worker concurrency cap to see why the scheduler skipped a busy but healthy worker. It does not measure GPU utilization. |
| `inference_worker_seconds` | Histogram · `worker` | One sample when a dispatched handler finishes, including failed attempts and time spent forwarding the response. Queue wait is excluded. | Compare workers' service durations; `_count` shows completed assignments per worker. A rising count proves traffic reached the dispatch path, not that generation succeeded. |
| `inference_active_streams` | Gauge · none | Increments after a successful upstream response passes the SSE content-type check; decrements when forwarding ends. | Shows open streams holding slots. A queued stream or one still waiting for upstream headers can occupy a different stage without appearing in this gauge. |
| `inference_worker_ready` | Gauge · `worker` | `1` if the registered worker is `READY` at scrape time, else `0`. | Shows which workers can be considered for routing. Zero also covers draining and stopped workers; consult `GET /internal/v1/workers` for the exact state. One does not promise a free slot. |
| `inference_worker_heartbeat_age_seconds` | Gauge · `worker` | Age of the last successful registration/readiness heartbeat at scrape time. | Compare with `-heartbeat-timeout` (default 15s) to distinguish missing heartbeats from other causes of routing exclusion. A failed readiness probe can exclude a worker before that timeout. |
| `inference_worker_events_total` | Counter · `worker`, `event` | Counts recorded health transitions: `unhealthy` and `recovered`. | Preserves short failures and repeated recoveries even if the worker is ready again by the next scrape. It is not a restart counter or a history of drain operations. |

**How to read the types.** Counters and histograms accumulate until gateway restart; use `rate()` or `increase()` over a time window. Gauges are snapshots. All three gateway histograms expose `_bucket` (cumulative count up to label `le`), `_sum` (total seconds) and `_count` (number of observations). Their finite bucket boundaries are 0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 30, 60, 120 and 300 seconds, plus `+Inf`. Histogram quantiles are estimates. Keep request IDs in logs, not metric labels: every distinct label combination creates another time series.

## vLLM and scrape health

The [provisioned dashboard](../deploy/grafana/dashboards/inference.json) selects two vLLM families because they answer questions the gateway cannot answer from HTTP timing alone:

| Family | Type | Why the dashboard uses it |
|---|---|---|
| `vllm:generation_tokens_total` | Counter, tokens | `rate(...[1m])` measures output tokens per second. Request throughput alone hides the difference between short and long generations. |
| `vllm:time_to_first_token_seconds` | Histogram, seconds | The p95 from `_bucket` estimates **model-server** time to first token. Compare it with gateway queue wait and request duration; it is not the first nonempty SSE delta measured at the client. |

These two are **dashboard choices, not the full scrape**. Other metric names and labels depend on the [vLLM exporter version](https://docs.vllm.ai/en/v0.10.2/design/metrics.html) and enabled features. With the GPU profile running and scraped, list the actual stored series for that job rather than assuming a fixed exporter inventory:

```sh
curl -fsSG http://localhost:19090/api/v1/label/__name__/values \
  --data-urlencode 'match[]={job="vllm"}' | jq -r '.data[]'
```

Prometheus itself generates `up` (scrape succeeded = 1), `scrape_duration_seconds`, `scrape_samples_scraped`, `scrape_samples_post_metric_relabeling` and `scrape_series_added` per target. These diagnose monitoring itself. `up{job="gateway"} == 1` means `/metrics` was reachable, not that any model was ready. Without the GPU profile, `up{job="vllm"} == 0` is expected. There is no separate hardware exporter for GPU utilization in this deployment.

## Example: did the gateway run out of slots or did generation slow down?

1. Check `sum by (reason) (increase(inference_admission_rejections_total[1m]))`. In the [24-client burst](experiments.md), 20 callers found the queue full and two timed out waiting. Those increments remain observable even after depth falls to zero.
2. Compare `histogram_quantile(0.95, sum by (le) (rate(inference_queue_wait_seconds_bucket[1m])))` with `inference_worker_in_flight`. Rising wait with workers near their caps points to admission pressure. If wait stays low, look at per-worker duration and vLLM first-token time instead. Do not subtract p95 values: the 95th-percentile observations need not belong to the same request.
3. For an individual failure, correlate the response's `X-Request-ID` with the gateway log. A backend 429 and a backend 500 both become gateway 502s; these metrics alone cannot distinguish them. See the [runbook](runbook.md) for dashboard access and health checks.
