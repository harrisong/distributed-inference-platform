# Architecture

## Services and connections

In Docker Compose, the client connects to the gateway on `localhost:18080`. Solid arrows show the inference path; dotted arrows show registration, heartbeats, and readiness checks. Admission, routing, and the registry all run inside the same Go gateway process.

```mermaid
flowchart LR
    client[Client]
    subgraph gateway[Go gateway]
        api[Chat API and response proxy]
        router[Bounded queue and configurable scheduler]
        registry[In-memory worker registry]
        api --> router
        registry -->|Readiness, capabilities, active counts| router
    end
    mock[Mock worker: deterministic echo]
    subgraph gpu[Optional GPU profile]
        agent[register-vllm: heartbeat sidecar]
        vllm[vLLM: serves Qwen on GPU]
    end
    client -->|POST /v1/chat/completions| api
    router -->|POST /internal/v1/inference| mock
    router -->|POST /v1/chat/completions| vllm
    mock -.->|Register and heartbeat| registry
    agent -.->|Register and heartbeat for vLLM| registry
    registry -.->|GET /readyz| mock
    registry -.->|GET /health| vllm
    subgraph monitoring[Optional observability profile]
        prom[Prometheus]
        grafana[Grafana dashboard]
    end
    prom -.->|Scrape gateway /metrics| api
    prom -.->|Scrape model server /metrics| vllm
    grafana -.->|Query time series| prom
```

The mock sends its own heartbeats. For vLLM, Compose waits for model-server health before starting the sidecar. The sidecar sends heartbeats, but the gateway probes vLLM directly and sends inference directly to it.

## One chat request

```mermaid
sequenceDiagram
    participant C as Client
    participant G as Gateway
    participant W as Selected worker (mock or vLLM)
    C->>G: POST /v1/chat/completions
    G->>G: Validate and find READY workers matching model and stream mode
    opt All compatible workers are busy
        G->>G: Wait for capacity within queue and time limits
    end
    alt No eligible worker or admission fails
        G-->>C: Error (unknown model, unavailable, overload, or deadline)
    else Worker slot reserved
        G->>W: Forward request once with request ID
        alt Non-streaming success
            W-->>G: JSON chat completion
            G-->>C: JSON chat completion
        else Streaming success
            loop As upstream data arrives
                W-->>G: SSE data
                G-->>C: Flush data to client
            end
            W-->>G: Final SSE marker [DONE]
            G-->>C: Forward [DONE]
        end
        G->>G: Release worker slot and wake waiting requests
    end
```

A slot stays occupied for the full response, including streaming. Failure or client cancellation also releases it; the gateway does not retry inference. See [failure semantics](failure-semantics.md) for timeouts and interrupted streams, and [worker lifecycle](lifecycle-state-machine.md) for recovery and drain.

Use trusted local clients and workers: registration is unauthenticated and permits the registrant to specify an HTTP destination. Loopback is the default. Compose waits for vLLM health before starting its heartbeat sidecar. The gateway routes only to READY workers and tracks active requests through completion for graceful drain.
