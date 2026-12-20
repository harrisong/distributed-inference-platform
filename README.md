# Distributed inference platform

A local Go gateway routes JSON and streaming chat completions to registered mock or vLLM workers. Requires Go 1.22 or later. Run the commands below from the repository root in each terminal.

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

From the project directory, run `docker compose up --build -d` for the mock stack or `docker compose --profile gpu up --build -d` to also serve Qwen2.5-0.5B-Instruct. GPU serving requires a running Linux Docker engine with NVIDIA GPU access and network access for the initial model download. The gateway is published on localhost:18080 so it can coexist with the native gateway. Wait for `docker compose logs register-vllm` and `docker compose ps -a` to show the registration job exited with code 0, then run:

```sh
curl -N http://localhost:18080/v1/chat/completions -H 'Content-Type: application/json' -d '{"model":"qwen","messages":[{"role":"user","content":"What is the capital of France?"}],"stream":true}'
```

Use `mock` for CPU-only testing, or omit `stream` for JSON. `curl -i http://localhost:18080/readyz` checks whether any worker is registered. If only the gateway is restarted, restart the mock and rerun `docker compose --profile gpu run --rm register-vllm` to restore registrations. Stop the stack with `docker compose --profile gpu down`.
