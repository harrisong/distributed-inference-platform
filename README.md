# Distributed inference platform

A local Go gateway routes JSON and streaming chat completions to registered mock or vLLM workers. Requires Go 1.22 or later. Run the commands below from the repository root in each terminal.

[Architecture diagrams: service connections and the path of a chat request](docs/architecture.md)

```sh
go build ./...
go test -race ./...
go run ./cmd/gateway
```

In a second terminal:

```sh
go run ./cmd/worker -latency 25ms
```

Optional second worker (separate terminal):

```sh
go run ./cmd/worker -listen 127.0.0.1:8082 -id worker-2 -fail-every 2
```

Once the worker logs `registered`, run:

```sh
curl -i http://127.0.0.1:8080/v1/chat/completions -H 'Content-Type: application/json' -d '{"model":"mock","messages":[{"role":"user","content":"hello"}]}'
```

Expected assistant content: `mock: hello`. Stop processes with Ctrl-C. See [architecture](docs/architecture.md), [contracts](docs/api-contracts.md), and [worker lifecycle](docs/lifecycle-state-machine.md).

### Docker and real model serving

For gateway limits, overload responses and disconnect behavior see [failure semantics](docs/failure-semantics.md).

From the project directory, run `docker compose up --build -d` for the mock stack or `docker compose --profile gpu up --build -d` to also serve Qwen2.5-0.5B-Instruct. GPU serving requires a running Linux Docker engine with NVIDIA GPU access and network access for the initial model download. The gateway is published on localhost:18080 so it can coexist with the native gateway. Wait for `curl -s localhost:18080/internal/v1/workers` to show `vllm-1` as `READY`, then run:

```sh
curl -N http://localhost:18080/v1/chat/completions -H 'Content-Type: application/json' -d '{"model":"qwen","messages":[{"role":"user","content":"What is the capital of France?"}],"stream":true}'
```

Use `mock` for CPU-only testing, or omit `stream` for JSON. `curl -i http://localhost:18080/readyz` checks whether any worker is ready. The mock and vLLM heartbeat sidecar restore missing registrations after gateway restart. Stop the stack with `docker compose --profile gpu down`.
