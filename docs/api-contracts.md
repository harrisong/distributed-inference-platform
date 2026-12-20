# HTTP contracts

POST JSON bodies (maximum 1 MiB). Chat accepts a nonempty model and messages with role (user, assistant or system) and nonempty text content. Optional `stream:true` requests SSE; each upstream read is flushed to the client. Normal completion ends with `data: [DONE]`. An interrupted stream may end without this marker. Without streaming the response is a JSON chat completion. Tools, temperature, max_tokens and other unrecognized fields are rejected.

Registration optionally specifies `streaming:true` and `backend:"vllm"`. Workers must implement readiness and renew their registration via heartbeats. A known model without a ready compatible worker returns 503. `GET /readyz` returns 204 on a listening mock or a gateway with at least one ready worker, otherwise 503. See [lifecycle](lifecycle-state-machine.md) for heartbeat, drain and registry endpoints.

`POST /internal/v1/workers` accepts `{ "id":"worker-1", "model":"mock", "url":"http://127.0.0.1:8081" }` and returns 204. Reusing an ID replaces that registration. `POST /internal/v1/inference` accepts the same chat subset and returns a completion or an injected 500. Every Nth valid matching request fails when `-fail-every N` is positive, after the configured delay.

Gateway chat errors: 400 invalid body, 404 model absent from a populated registry, 503 empty registry, 502 unavailable or failed worker, 504 upstream deadline before response headers. Chat responses carry `X-Request-ID`; errors include `error.message` and `error.request_id`. Client cancellation propagates to the upstream HTTP request.
