# Replaying failure experiments with Prometheus and Grafana

The client, Prometheus, and Grafana answer different questions. A client can prove that an SSE body lacked `[DONE]`. Prometheus can show whether the gateway released the worker slot and which outcome it counted. Grafana can show those collected series, but is not an independent measurement of generation. This replay records all three instead of treating a `/metrics` response as proof of a successful scrape.

## Results

**Recorded run, 20 December 2026:** [actual Prometheus samples, Grafana frames and client transcripts (gzipped JSON)](../benchmarks/results/monitoring/observations.json.gz) · [29 timestamped windows](../benchmarks/results/monitoring/windows.json). The image below is a browser capture of Grafana querying the experiment's Prometheus database, not a chart generated from the client results.

![Grafana evidence dashboard: peak queue depth 3, 20 queue-full and 2 expired-wait rejections, 98 survivor and 89 victim dispatches, 100 successes and 87 errors over the kill and recovery window, and one active stream.](../benchmarks/results/monitoring/grafana.png)

### Scheduling and saturation

WSL/Linux host, AMD Ryzen AI 9 HX 370; Go 1.22.2 gateway binaries in the Docker lab. Each policy handled 1,200 mock requests across five fresh gateways. Prometheus recorded 240 `outcome="200"` handlers per trial; the count returned through Grafana matched each time. Medians below are across **per-trial** values. Client throughput and percentiles come from the workload; mean queue wait is gateway histogram sum / count, and completed assignments use worker histogram counts. The two latency sources measure different intervals.

| Policy | Client req/s | Client p50 / p95 / p99 ms | Prometheus mean queue wait ms | Fast / slow dispatches |
|---|---:|---|---:|---:|
| Round-robin | 317.7 | 21.62 / 58.76 / 69.83 | 6.46 | 192 / 48 |
| Least-in-flight | 368.7 | 22.18 / 59.33 / 70.87 | 6.31 | 195 / 45 |
| Estimated-load | 383.1 | 20.55 / 59.34 / 72.63 | 6.06 | 197 / 43 |

Estimated-load had the highest median throughput and the **highest** median client p99 here. These loopback trials are not GPU benchmarks. In the separate **24-client burst**, Grafana showed a sampled queue peak of **3**, plus **20** `queue_full` and **2** `wait_expired`. Client p95/p99 across all burst outcomes were 277.39/366.32 ms. The gateway's **four** successful handlers include two burst clients **plus** the baseline and recovery probes. Comparing them directly to two burst successes would be a denominator error.

### Failure, recovery and streaming

| Experiment | What Prometheus or Grafana observed | What required separate evidence |
|---|---|---|
| Kill a busy worker | Victim readiness sampled at both 1 and 0; one `unhealthy` event. Final dispatch counts were 98 survivor / 89 victim. Grafana recorded 100 successful handlers and 87 `502`s. | During load, clients saw 88 successes and 87 failures. Twelve later probes explain the other successes. The registry observed exclusion after 3.985 s; eight post-exclusion probes all went to the survivor. Restarting the victim was a replacement registration, not necessarily a `recovered` heartbeat event. |
| Drain | One `200`, one `503`, one `504`; one completed assignment on each of `drain` and `slow`. | Registry and process checks distinguish `STOPPED` from actual process exit; readiness zero alone cannot. The 504 was a request deadline, not a drain timer. |
| Gated SSE | Peak active streams 1; three completed assignments; two `200` outcomes and one `client_cancelled`. | Only one of the two 200 streams reached `[DONE]`. The client transcript, not the HTTP counter or gauge, establishes truncation. |
| Backend faults (3 trials) | In **each**: four `502`, three `503`, one `404`, one `504`, one `stream_error`, and one `200`; seven dispatched handlers. Grafana returned the same counters. | The successful-status JSON had the wrong shape. An upstream 429 and 500 were both gateway 502s. The stream deadline delivered partial data; only the body and client observations distinguish these cases. Registration and heartbeat failures are not chat-handler outcomes. |
| Queued cancellation and drain (3 trials) | Each ended with two completed worker assignments, two `200`, one `503` and one `client_cancelled`. **Peak scraped queue depth was 0 in all three trials.** | The test observed depth 1 at the registry before cancellation/drain. The shorter transient was missed even at 100 ms. A zero gauge graph is not proof that nobody waited. |
| Gateway crash (3 trials) | The new gateway recorded two `200`s and one assignment each to `busy` and `retired`. | Both original clients got a transport disconnect; neither had an HTTP outcome recorded by the killed process. Registry snapshots show that the previously drained worker became eligible again. No surviving counter reconstructs the lost queue. |

### Real model, measured separately

Five successful sequential Qwen streams on vLLM 0.10.2 / RTX 5070 Ti Laptop GPU produced **19 generated tokens** in the vLLM counter and **five TTFT observations** with a sum of **0.12283 s** (model-server mean **24.57 ms**). The gateway and Grafana counted five 200 handlers and five GPU assignments. Client first-content times were 85.65, 16.59, 19.60, 16.05 and 15.17 ms. The first stream took **42.82 s** to reach `[DONE]`, despite early first content; the other four finished in **35–50 ms**. The capture establishes where those timestamps fell, not the cause of the long first completion. The run is too small to generalize GPU tail latency. An earlier capture attempt hit the harness's ten-second client timeout on the GPU path; the recorded complete replay uses a 120-second GPU client timeout.

## Run the replay

Use a Linux Docker engine and Go 1.22+. Run the following from the repo root. The lab network, processes and Prometheus database are separate from the development stack. The optional GPU service needs NVIDIA access, free VRAM and network access to load Qwen. The default accounts below apply only to this disposable loopback Grafana instance.

```sh
export EVIDENCE_WORK=$(mktemp -d)
chmod 755 "$EVIDENCE_WORK"  # allow the Prometheus container to read target discovery
printf '[]\n' > "$EVIDENCE_WORK/targets.json"
for bin in gateway worker; do CGO_ENABLED=0 go build -o "$EVIDENCE_WORK/$bin" "./cmd/$bin"; done
compose() { docker compose -p inference-observed -f benchmarks/monitoring/compose.yaml "$@"; }
compose --profile gpu up -d --wait
compose exec -T lab python /src/benchmarks/monitoring/capture.py --gpu
compose exec -T lab python /src/benchmarks/monitoring/dashboard.py
compose port grafana 3000
```

For a CPU-only replay omit both `--profile gpu` and `--gpu`. On the printed Grafana port, open `/d/experiment-evidence` as `admin` / `admin`; `/d/inference` is the normal provisioned dashboard. Use the UTC epoch bounds from `windows.json` as the dashboard time range. Copy `observations.json.gz` and `windows.json` from `$EVIDENCE_WORK` before removing the lab with `compose --profile gpu down -v`. Keep the captures; the time-series database in the lab is disposable.

To compare Prometheus's final counter samples with the Grafana datasource responses without starting Docker, run `python3 benchmarks/monitoring/summarize.py benchmarks/results/monitoring/observations.json.gz`.

## Method and artifact format

- **Prometheus:** 100 ms scrapes for temporary gateways, 1 s for vLLM. The shipped monitoring stack normally scrapes every **5 s**. This is an intentionally instrumented experiment, not a benchmark of monitoring overhead. File discovery assigns each gateway an `experiment` label. Every window begins after a successful `up` check and ends only after a post-workload sample. Prometheus range-vector results retain the original scrape timestamps; an evaluation step is not misrepresented as a new sample.
- **Grafana:** the runner retrieves the deployed `/api/dashboards/uid/inference`, takes its actual panel PromQL, scopes gateway series to the experiment, and submits the queries through Grafana's `/api/ds/query` against the provisioned Prometheus datasource. The saved request, panel titles and response frames include empty series when there are insufficient samples. An additional instant query records handler counts, even when a short run falls between Grafana range steps. The results dashboard uses absolute-window `max_over_time` and `last_over_time` queries; it does not load client JSON into Grafana.
- **Workload:** five trials per scheduler, three per extended failure scenario, one per original lifecycle/overload/stream scenario. The scheduler replay uses separate native processes and a Python HTTP load generator (12 clients × 20 requests; 10/50 ms workers with accurate estimates). It preserves the workload, not the original in-process benchmark's speed. Streaming's existing gate is held until Prometheus samples the open stream; this intentionally changes its duration. GPU mode adds five sequential Qwen chat streams after readiness.
- **Inspect:** `gzip -dc observations.json.gz | jq '.overload | {from,to,client,panels:.grafana.panels}'`. Each window stores client/registry observations, selected Prometheus time series, and Grafana query requests and frames. Times are Unix seconds except Grafana request bounds (milliseconds). Prometheus values are strings. Missing series, especially label combinations before their first event, are not observed zeroes. Worker counters reset on gateway restart. A percentile from histogram buckets is an estimate, not the percentile of the individual client timings.
