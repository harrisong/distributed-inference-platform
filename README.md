# Distributed inference platform

A local Go gateway routes JSON and streaming chat completions to registered mock or vLLM workers. Requires Go 1.22 or later. Run the commands below from the repository root in each terminal.

[Architecture diagrams: service connections and the path of a chat request](docs/architecture.md)

Compare scheduling strategies with `go run ./cmd/scheduling-benchmark`. See [scheduling and benchmark methodology](docs/scheduling.md) for flags, workload and measurements.

Choose either the native Go setup below or [Docker Compose](#docker-and-real-model-serving). Both expose the gateway at `http://localhost:18080`, so run only one at a time. If Compose is already running, skip the native startup commands.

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

Once the worker logs `registered`, run:

```sh
curl -i http://localhost:18080/v1/chat/completions -H 'Content-Type: application/json' -d '{"model":"mock","messages":[{"role":"user","content":"hello"}]}'
```

Expected assistant content: `mock: hello`. Stop processes with Ctrl-C. See [architecture](docs/architecture.md), [contracts](docs/api-contracts.md), and [worker lifecycle](docs/lifecycle-state-machine.md).

### Docker and real model serving

For gateway limits, overload responses and disconnect behavior see [failure semantics](docs/failure-semantics.md).

From the project directory, run `docker compose up --build -d` for the mock stack or `docker compose --profile gpu up --build -d` to also serve Qwen2.5-0.5B-Instruct. GPU serving requires a running Linux Docker engine with NVIDIA GPU access and network access for the initial model download. Wait for `curl -s http://localhost:18080/internal/v1/workers` to show `vllm-1` as `READY`, then run:

```sh
curl -N http://localhost:18080/v1/chat/completions -H 'Content-Type: application/json' -d '{"model":"qwen","messages":[{"role":"user","content":"What is the capital of France?"}],"stream":true}'
```

Use `mock` for CPU-only testing, or omit `stream` for JSON. `curl -i http://localhost:18080/readyz` checks whether any worker is ready. The mock and vLLM heartbeat sidecar restore missing registrations after gateway restart. Stop the stack with `docker compose --profile gpu down`.
