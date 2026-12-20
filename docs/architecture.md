# Architecture

Client → gateway → one worker, over HTTP. The gateway stores registrations in memory and routes round-robin among workers matching the model and requested streaming capability. A mock JSON call has a ten-second upstream timeout; streaming and vLLM calls have five minutes. Requests are never retried. vLLM receives the supported chat request directly on its OpenAI endpoint. The mock echoes the final message; completion IDs and timestamps are metadata.

Use trusted local clients and workers: registration is unauthenticated and permits the registrant to specify an HTTP destination. Loopback is the default. Compose waits for vLLM health before starting its heartbeat sidecar. The gateway routes only to READY workers and tracks active requests through completion for graceful drain.
