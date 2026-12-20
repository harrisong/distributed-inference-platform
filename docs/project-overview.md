# Distributed inference: from a chat request to a worker slot

**Homepage project entry:** A Go inference gateway exposes one chat endpoint across heterogeneous workers. It selects a ready worker, bounds queueing under load, and forwards JSON or streaming responses. Run it locally with deterministic mock workers or a GPU-backed Qwen model through vLLM. [Architecture](architecture.md) · [Run locally](../README.md#start-with-docker-compose) · [Monitoring](runbook.md).

## 1. Building an OpenAI-compatible gateway

A client should not need to know whether a response comes from a GPU or a mock. The gateway validates its supported chat subset, selects a matching worker, and forwards the same request ID upstream. For streaming it flushes each upstream read instead of waiting for generation to finish. A slot stays occupied until forwarding ends. A live Qwen smoke check delivered `Tok`, `yo`, then `[DONE]`; that establishes streaming interoperability, not a token-latency guarantee. Follow the [request sequence diagram](architecture.md#one-chat-request), [wire contract](api-contracts.md), and [streaming tests](../internal/platform/platform_test.go).

## 2. Readiness is different from registration

A registered address becomes stale when a process dies. The control plane probes readiness before admitting a worker; mock workers send their own heartbeats and a companion service does so for vLLM. New requests skip workers that fail readiness or exceed the heartbeat timeout. Draining uses a different transition: stop assigning new work but let active requests finish. The registry is in memory, so the design relies on re-registration after gateway restart. See the [component diagram](architecture.md#services-and-connections), [state transitions](lifecycle-state-machine.md) and [lifecycle test](../internal/platform/lifecycle_test.go).

## 3. Scheduling within capacity constraints

Filtering comes before scoring: only READY workers serving the model, supporting the requested streaming mode, and below their concurrency cap participate. Round-robin rotates; least-in-flight counts assignments; estimated-load combines active assignments, shared queue depth and a configured service-time estimate. The last policy can prefer a busy fast worker over an idle slow one. The gateway does not measure GPU headroom or learn those estimates. Compare the [selector](../internal/platform/scheduler.go), [example decisions](../internal/platform/scheduler_test.go) and [benchmark design](scheduling.md).

## 4. Walkthrough: what happens when a worker dies?

Run `bash scripts/demo-failover.sh` from the repository root. It needs Bash, Docker Compose, curl and jq, not a GPU. It uses an isolated project, a dynamically allocated loopback port, and two workers serving the **same** model. Each snapshot prints registry state and the same per-worker dispatch histogram counts available to Prometheus. Here is the observed run:

| Moment | Worker 1 | Worker 2 | Cumulative dispatch counts (1 / 2) |
|---|---|---|---:|
| Two requests before failure | READY | READY | 1 / 1 |
| Kill worker 2, wait for exclusion, send two requests | READY | UNHEALTHY | 3 / 1 |
| Restart worker 2, wait for readiness, send two requests | READY | READY | 4 / 2 |

All six responses contained `mock: demo`. The demonstration waits for observed state rather than assuming an instantaneous failover. During the detection window, requests can still fail. In-flight work is not replayed, and a broken stream can end without `[DONE]`. The script does not kill a worker mid-generation or measure recovery time. See the [runnable demo](../scripts/demo-failover.sh), [failure semantics](failure-semantics.md), and [runbook](runbook.md) for the corresponding Grafana panels.

## 5. Benchmarking throughput against tail latency

Run `go run ./cmd/scheduling-benchmark`. In the [recorded CSV](../benchmarks/results/mock-scheduling.csv), each policy handled 240 non-streaming mock requests from 12 concurrent clients on a Ryzen AI 9 HX 370, WSL Linux, Go 1.22.2. The workers delayed responses by 10 and 50 ms; each accepted four concurrent requests. Estimated-load delivered the highest throughput in this run (406.4 requests/s versus 353.3 for round-robin), but its p99 was also **higher** (84.43 ms versus 69.17 ms). Each run took less than a second. These are mock HTTP measurements, not GPU token-generation benchmarks. For actual model timing, inspect vLLM's first-token histogram and generation-token counter separately from gateway end-to-end latency. See [methodology and an earlier run](scheduling.md).

### Evidence-based résumé bullets

- Built a Go gateway for JSON and SSE chat completions with vLLM integration, bounded admission, worker heartbeats, readiness probes, and graceful drain.
- Demonstrated worker exclusion and recovery in a reproducible two-container failure experiment; verified the surviving worker handled both post-exclusion requests and both workers resumed sharing traffic after recovery.
- Compared three routing policies under the same 240-request workload, reporting throughput, tail latency, queue wait, dispatch distribution, and errors.
