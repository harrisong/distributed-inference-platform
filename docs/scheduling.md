# Scheduling and benchmark methodology

Select the gateway policy with `-scheduler round-robin` (default), `least-in-flight`, or `estimated-load`. All policies select under the admission lock from READY, compatible workers with a free slot. Round-robin rotates among those candidates, so saturation can produce uneven distribution. Least-in-flight minimizes active assignments. Estimated-load minimizes `(1 + active + queuedForModel / candidateCount) × service_ms`, using fractional queue share. This is a heuristic: queued requests are awaiting assignment, not sitting in individual worker queues. Equal scores use the round-robin cursor.

Set the mock worker's `-service-ms` independently of its `-latency`, or include `service_ms` in a registration. An omitted or zero estimate uses 100 ms. The gateway does not learn service times from completions.

## Reproduce

Run `go run ./cmd/scheduling-benchmark` from the repository root. Each strategy gets a fresh gateway and two deterministic mock HTTP workers with delays and estimates of 10 and 50 ms. Twelve concurrent clients each send 20 identical non-streaming chat requests against model `mock`, issuing the next request after the previous one finishes. Worker concurrency is four; queue capacity is 32. Timing excludes registration. Throughput counts all completed attempts, latency percentiles use nearest rank, and mean queue time includes zero for requests that did not wait; undispatched errors have no queue timing. Worker counts are recorded on receipt of inference. No GPU or running Compose environment is required.

One local run on WSL Linux, AMD Ryzen AI 9 HX 370, Go 1.22.2:

| Policy | Duration (s) | Requests/s | p50 / p95 / p99 (ms) | Mean queue (ms) | Fast / slow requests | Errors |
|---|---:|---:|---|---:|---:|---:|
| Round-robin | 0.677 | 354.7 | 20.49 / 59.17 / 83.51 | 7.45 | 193 / 47 | 0% |
| Least-in-flight | 0.683 | 351.3 | 20.06 / 57.76 / 72.87 | 7.18 | 195 / 45 | 0% |
| Estimated-load | 0.610 | 393.5 | 20.88 / 55.78 / 74.28 | 6.88 | 199 / 41 | 0% |

These short loopback runs share a Go process, use accurate service estimates, and exclude token generation, network variability and GPU batching. Repeat runs before interpreting differences, especially tail latency.
