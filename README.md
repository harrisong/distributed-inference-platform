# Distributed inference platform

A local Go gateway routes JSON and streaming chat completions to registered mock or vLLM workers. Run the commands below from the repository root. Both Docker Compose and the native setup expose `http://localhost:18080`; choose one so they don't compete for the same port.

[Architecture diagrams: service connections and the path of a chat request](docs/architecture.md)

[Observability runbook: start Prometheus and Grafana, diagnose overload and unhealthy workers](docs/runbook.md)

Compare scheduling strategies with `go run ./cmd/scheduling-benchmark`. See [scheduling and benchmark methodology](docs/scheduling.md) for flags, workload and measurements.

## Start with Docker Compose

Choose one command. All four start the gateway and mock worker; only the GPU options require NVIDIA GPU access and an initial model download. No host Go installation is needed.

| Stack | Startup command |
|---|---|
| Mock only (CPU) | `docker compose up --build -d` |
| Mock + Prometheus and Grafana (CPU) | `docker compose --profile observability up --build -d` |
| Mock + Qwen via vLLM (GPU) | `docker compose --profile gpu up --build -d` |
| Mock + Qwen + Prometheus and Grafana | `docker compose --profile gpu --profile observability up --build -d` |

Check `curl -s http://localhost:18080/internal/v1/workers` for a `READY` worker, then [send a mock request](#send-a-mock-request) or [stream from Qwen](#stream-from-qwen). With observability enabled, open the [Grafana dashboard](http://localhost:13000/d/inference) or [Prometheus targets](http://localhost:19090/targets). To stop any combination, run `docker compose --profile gpu --profile observability down`.

## Start natively with Go 1.22 or later

```sh
go build ./...
go test -race ./...
go run ./cmd/gateway -listen 127.0.0.1:18080
```

In a second terminal:

```sh
go run ./cmd/worker -gateway http://localhost:18080 -latency 25ms
```

Optional second worker (separate terminal):

```sh
go run ./cmd/worker -gateway http://localhost:18080 -listen 127.0.0.1:8082 -id worker-2 -fail-every 2
```

## Send a mock request

```sh
curl -i http://localhost:18080/v1/chat/completions -H 'Content-Type: application/json' -d '{"model":"mock","messages":[{"role":"user","content":"hello"}]}'
```

Expected assistant content: `mock: hello`. Stop native processes with Ctrl-C. See [architecture](docs/architecture.md), [contracts](docs/api-contracts.md), and [worker lifecycle](docs/lifecycle-state-machine.md).

## Stream from Qwen

For gateway limits, overload responses and disconnect behavior see [failure semantics](docs/failure-semantics.md).

With the `gpu` profile enabled, wait for `curl -s http://localhost:18080/internal/v1/workers` to show `vllm-1` as `READY`, then run:

```sh
curl -N http://localhost:18080/v1/chat/completions -H 'Content-Type: application/json' -d '{"model":"qwen","messages":[{"role":"user","content":"What is the capital of France?"}],"stream":true}'
```

Omit `stream` for JSON. `curl -i http://localhost:18080/readyz` checks whether any worker is ready. The mock and vLLM heartbeat sidecar restore missing registrations after gateway restart.
