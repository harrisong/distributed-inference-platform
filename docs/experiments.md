# Experiments: measured behavior and acceptance gaps

From the repository root on Linux with Go and Python 3, run `python3 benchmarks/experiments.py > experiments-local.json`. The runner builds the current binaries, uses temporary loopback listeners, injects failures only into its own processes, and cleans up on exit. [Machine-readable results](../benchmarks/results/experiments.json) include all scheduling trials, burst latencies, queue samples, and lifecycle/stream outcomes. No service configuration was changed to make failed criteria pass.

Environment: AMD Ryzen AI 9 HX 370, WSL Linux, Go 1.22.2. A–D used deterministic mock workers. E used both a gated HTTP fixture and a separate single-client GPU smoke measurement. Timing uses the client's monotonic clock. Unless noted, failure scenarios were run once; loopback timings include OS scheduling and polling.

### A. Scheduler comparison — 5 repetitions, 3,600 requests

Each repetition used a fresh gateway per strategy, 12 closed-loop clients, 240 identical chats, 10/50 ms workers, four slots each and queue capacity 32. Median of the five **per-run** statistics (not pooled percentiles):

| Policy | seconds | requests/s | p50 / p95 / p99 ms | mean queue ms | fast / slow | errors |
|---|---:|---:|---|---:|---|---:|
| Round-robin | 0.699 | 343.5 | 20.00 / 59.01 / 74.08 | 7.37 | 192 / 48 | 0 |
| Least-in-flight | 0.725 | 331.1 | 21.04 / 58.46 / 77.47 | 7.35 | 194 / 46 | 0 |
| Estimated-load | 0.600 | 400.3 | 21.17 / 57.85 / 70.03 | 7.27 | 197 / 43 | 0 |

Estimated-load had the highest median throughput here, with accurate service estimates. The workers were not GPUs, policy order was fixed, and sub-second runs do not establish steady-state production performance.

### B. Kill a worker during traffic

Four clients submitted requests with a 40 ms pause between replies. Workers had 100 and 350 ms delays and a 4 s heartbeat timeout. At SIGKILL, both had two active requests. The killed worker was observed UNHEALTHY **3.993 s** later. Routing uses that same state transition as its cutoff; this is a polling observation, not an independent internal dispatch timestamp. The loaded interval produced **88 successes and 87 HTTP 502s** (including calls during the detection window; no per-request attribution for the two interrupted assignments). No retries hid those failures. Eight post-exclusion requests all went to the survivor; the victim's dispatch count stayed at 87. Starting a replacement with the same ID but a new endpoint took **13.7 ms** to observed READY; the next four calls split 2/2. This demonstrates redistribution after detection, not seamless failover.

### C. Burst above capacity

One 180 ms worker, one slot, three waiters, 260 ms maximum queue wait, 24 synchronized clients. The observed maximum queue depth was **3**. Two requests completed; **20 got queue-full 429s and two got queue-wait-expired 429s** (91.7% rejection). One successful waiter spent 174.77 ms queued. Burst p95/p99 across **all outcomes** were 271.02/370.53 ms. Sampled gateway RSS ranged from 10,368 to 10,944 KiB; this measures one short burst, not a memory ceiling. The post-burst probe had zero queue wait and completed 0.586 s after burst start. The worker stayed available; saturation was handled through slot accounting, not a health failure.

### D. Drain — partial acceptance

Draining a worker during its 300 ms request yielded DRAINING, a 503 for a new request, and a 200 for the existing request after 303.44 ms. At zero active requests it transitioned to STOPPED **but remained registered and its process was alive**. The runner explicitly terminated it. A 2 s worker with a 600 ms request deadline produced a 504 at 603.75 ms and then STOPPED. This bounds that request, **not drain duration independently**. Automatic deregistration, process shutdown and a dedicated drain timeout are not implemented; the full D criterion is unmet.

### E. Streaming — client correctness and an accounting gap

The fixture sent a first content event and withheld the second until the client had read the first. First content was visible at 2.46 ms, before generation could finish. The complete stream delivered `one`, `two`, `[DONE]` in order. Disconnecting after the first event released the worker slot before the fixture was allowed to finish. Closing the upstream after one event produced an incomplete client stream without `[DONE]`. In all three cases the active-stream gauge and in-flight count went from one to zero. The gateway counted the client cancellation, but counted the truncated upstream stream as HTTP 200: a clean transport EOF without the application-level completion marker is **not distinguished from success** in request metrics. This fixture exercises premature EOF, not every TCP failure mode.

**Real model, measured separately:** With the GPU Compose profile already running, execute `python3 benchmarks/qwen-stream.py > qwen-local.json`. Qwen2.5-0.5B-Instruct on vLLM 0.10.2 / RTX 5070 Ti Laptop delivered `Tok` at 105.223 ms and `yo` at 184.507 ms; `[DONE]` arrived at 221.013 ms. [Raw client events](../benchmarks/results/qwen-stream.json). These are client-observed chunk times for one prompt, not server TTFT distributions or per-token latency guarantees. No GPU worker was killed.
