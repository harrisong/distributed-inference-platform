# Architecture

Client → gateway → one worker, over HTTP. The gateway stores registrations in memory and routes round-robin among workers matching the model and requested streaming capability. A mock JSON call has a ten-second upstream timeout; streaming and vLLM calls have five minutes. Requests are never retried. vLLM receives the supported chat request directly on its OpenAI endpoint. The mock echoes the final message; completion IDs and timestamps are metadata.

Use trusted local clients and workers: registration is unauthenticated and permits the registrant to specify an HTTP destination. Loopback is the default. Compose waits for vLLM health before registration. Gateway readiness reflects registry membership; ongoing health monitoring and admission control are later milestones.
