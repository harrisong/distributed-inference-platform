# Worker lifecycle

Registration probes `/readyz` (mock) or `/health` (vLLM) before admitting a worker as READY. Heartbeats every three seconds trigger the same probe. A failed probe or heartbeat older than `-heartbeat-timeout` (default 15s) makes the worker UNHEALTHY. A heartbeat from an unhealthy worker puts it in RECOVERING during the probe; only success restores READY. Timeout indicates suspicion, not permanent failure: shorter timeouts can falsely exclude delayed workers.

The gateway checks deadlines every second and before selection. `POST /internal/v1/workers/{id}/drain` immediately closes admission without cancelling existing requests. The gateway counts a stream as active until its handler returns. At zero active requests DRAINING becomes STOPPED. Heartbeats cannot undo drain; explicitly register again to resume. Replacement while active returns 409. Drain is a routing operation, not process termination.

`GET /internal/v1/workers` reports each worker's state, last successful heartbeat and in-flight count plus desired, ready and shortfall counts. Configure the target with `-desired-workers`; reconciliation expires stale registrations and reports deficits, without starting containers. The registry is in-memory: after gateway restart workers register again, including previously drained processes.
