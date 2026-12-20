# Operating the local inference dashboard

See the [metric reference](metrics.md) for exact names, units, labels, recording points and interpretation limits.

Run `docker compose --profile observability up --build -d` (add `--profile gpu` before `up` for Qwen). Use [Grafana](http://localhost:13000/d/inference), initially `admin` / `admin`, and [Prometheus targets](http://localhost:19090/targets). The gateway also serves plain metrics at `http://localhost:18080/metrics`. A down vLLM scrape target is expected without the GPU profile. Generate chat requests over at least a minute for rate panels; idle periods can have undefined percentiles.

**Overload or slow responses:** Compare gateway p95/p99 against queue wait, depth and 429 rejection counts. Sustained waiting with workers at their concurrency cap indicates admission pressure. For low queue wait but rising latency, inspect worker duration (`inference_worker_seconds_bucket`), active streams and vLLM time to first token. Scrapes can miss short spikes in depth; rejection counters retain them. Outcomes 502/504 indicate upstream failures or deadlines; `stream_error` indicates a read failure after streaming began. Use the response's `X-Request-ID` to find the JSON completion log: `docker compose logs gateway | grep -F '"request_id":"req-1"'` (substitute your ID; IDs reset at restart).

**Unhealthy worker:** Check `curl -s localhost:18080/internal/v1/workers` for exact state. Readiness zero may mean unhealthy, recovering, draining or stopped. Compare heartbeat age to the configured timeout (default 15 seconds); check `docker compose logs mock` or `docker compose logs register-vllm vllm`. Verify `/readyz` on the mock or `/health` on vLLM from the Compose network. Successful heartbeats and probes restore an unhealthy worker; they do not undo an explicit drain.

Gateway counters reset on process restart. Worker duration includes response forwarding; its histogram count gives dispatches per worker. `vllm:*` metrics come from the model server, including token counts and generation timings. The mock does not report token or GPU measurements. GPU hardware utilization is not collected by this stack.
