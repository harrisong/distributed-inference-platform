"""Run inside the isolated monitoring Compose project (see docs/monitoring-experiments.md)."""

import base64
import concurrent.futures
import contextlib
import gzip
import importlib.util
import json
import math
from pathlib import Path
import re
import sys
import time
import urllib.parse
import urllib.request

sys.path.insert(0, "/src/benchmarks")
import experiments as exp

spec = importlib.util.spec_from_file_location(
    "extended", "/src/benchmarks/failure-modes.py"
)
extended = importlib.util.module_from_spec(spec)
spec.loader.exec_module(extended)
work = Path("/work")
grafana = "http://grafana:3000"
prom = "http://127.0.0.1:9090"


def api(url, body=None):
    headers = {"Content-Type": "application/json"}
    if url.startswith(grafana):
        headers["Authorization"] = "Basic " + base64.b64encode(b"admin:admin").decode()
    req = urllib.request.Request(
        url, None if body is None else json.dumps(body).encode(), headers
    )
    with urllib.request.urlopen(req, timeout=30) as res:
        return json.load(res)


def query(expr, at=None):
    args = {"query": expr}
    if at is not None:
        args["time"] = at
    return api(prom + "/api/v1/query?" + urllib.parse.urlencode(args))["data"]["result"]


def schedule(directory, cleanup, factory, policy):
    s = factory(directory, cleanup, "-scheduler", policy)
    for name, ms in [("fast", 10), ("slow", 50)]:
        s.start(
            "worker",
            "-gateway",
            s.origin,
            "-listen",
            exp.port(),
            "-id",
            name,
            "-latency",
            f"{ms}ms",
            "-service-ms",
            str(ms),
        )
        exp.poll(lambda: s.state(name) == "READY")

    def client(_):
        return [s.chat() for _ in range(20)]

    start = time.monotonic()
    with concurrent.futures.ThreadPoolExecutor(12) as pool:
        rows = [r for batch in pool.map(client, range(12)) for r in batch]
    duration = time.monotonic() - start
    lat = sorted(r["latency_ms"] for r in rows)
    assert all(r["status"] == 200 for r in rows)
    return {
        "requests": 240,
        "seconds": duration,
        "rps": 240 / duration,
        "client_ms": [lat[math.ceil(p * 240) - 1] for p in (0.5, 0.95, 0.99)],
        "dispatches": s.counts(),
    }


def qwen(directory, cleanup, factory):
    s = factory(directory, cleanup, "-heartbeat-timeout", "2m")
    reg = {
        "id": "gpu",
        "url": "http://vllm:8000",
        "model": "qwen",
        "backend": "vllm",
        "streaming": True,
    }
    with exp.request(s.origin, exp.registry, reg) as res:
        assert res.status == 204
    body = exp.payload(True)
    body["model"] = "qwen"
    body["messages"][0]["content"] = "Name the capital of Japan in one word."
    output = []
    for _ in range(5):
        start = time.monotonic()
        events = []
        req = urllib.request.Request(
            s.origin + exp.chat_path,
            json.dumps(body).encode(),
            {"Content-Type": "application/json"},
        )
        with urllib.request.urlopen(req, timeout=120) as res:
            for line in res:
                if line.startswith(b"data: "):
                    events.append(
                        [
                            round((time.monotonic() - start) * 1000, 2),
                            line.decode().strip()[6:],
                        ]
                    )
        assert events[-1][1] == "[DONE]"
        output.append(events)
    return output


def run():
    exp.poll(
        lambda: api(grafana + "/api/dashboards/uid/inference").get("dashboard"),
        timeout=60,
    )
    dashboard = api(grafana + "/api/dashboards/uid/inference")["dashboard"]
    records = {}
    manifests = []
    cases = [
        (f"{p}-{i}", lambda d, c, f, p=p: schedule(d, c, f, p))
        for i in range(1, 6)
        for p in ["round-robin", "least-in-flight", "estimated-load"]
    ]
    cases.extend(
        [
            (fn.__name__, fn)
            for fn in [exp.failure, exp.overload, exp.drain, exp.streaming]
        ]
    )
    cases.extend(
        [
            (f"{fn.__name__}-{i}", fn)
            for i in range(1, 4)
            for fn in [
                extended.worker_faults,
                extended.queued_transitions,
                extended.restart,
            ]
        ]
    )
    if "--gpu" in sys.argv:
        cases.append(("qwen", qwen))
    for name, fn in cases:
        print(name, flush=True)
        start = time.time()
        label = f'experiment="{name}"'

        def factory(directory, cleanup, *opts):
            s = exp.Stack(directory, cleanup, *opts)
            tmp = work / "targets.tmp"
            tmp.write_text(
                json.dumps(
                    [
                        {
                            "targets": [s.origin.split("//")[1]],
                            "labels": {"experiment": name},
                        }
                    ]
                )
            )
            tmp.replace(work / "targets.json")
            exp.poll(lambda: query(f"up{{{label}}} == 1"))
            return s

        with contextlib.ExitStack() as cleanup:
            if fn is exp.streaming:
                # Keep the backend gate closed until a real scrape has seen the open stream.
                result = fn(
                    "/work",
                    cleanup,
                    factory,
                    lambda: exp.poll(
                        lambda: query(f"inference_active_streams{{{label}}} == 1")
                    ),
                )
            else:
                result = fn("/work", cleanup, factory)
            finished = time.time()
            exp.poll(
                lambda: query(
                    f"timestamp(inference_queue_depth{{{label}}}) > {finished}"
                )
            )
            if name == "qwen":
                exp.poll(
                    lambda: query(
                        f"timestamp(vllm:generation_tokens_total) > {finished}"
                    )
                )
            end = time.time()
            window = math.ceil(end - start)
            selected = f'{{{label},__name__=~"inference_.*|up"}}[{window}s]'
            samples = query(selected, end)
            # An instant range-vector query preserves actual scrape timestamps (no query_range interpolation).
            assert any(
                s["metric"]["__name__"] == "inference_requests_total" for s in samples
            )
            if name == "qwen":
                samples += query(
                    f'{{job="vllm",__name__=~"up|vllm:generation_tokens_total|vllm:time_to_first_token_seconds_.*"}}[{window + 2}s]',
                    end,
                )
            panel_queries = []
            refs = {}
            for panel in dashboard["panels"]:
                if panel["id"] >= 7 and name != "qwen":
                    continue
                for target in panel["targets"]:
                    ref = str(panel["id"]) + target["refId"]
                    expr = re.sub(
                        r"(inference_[a-z_]+)", r"\1{" + label + "}", target["expr"]
                    )
                    refs[ref] = panel["title"]
                    panel_queries.append(
                        {
                            "refId": ref,
                            "datasource": {
                                "type": "prometheus",
                                "uid": "inference-prom",
                            },
                            "expr": expr,
                            "range": True,
                            "instant": False,
                            "intervalMs": 100,
                            "maxDataPoints": 1000,
                        }
                    )
            # Include a point-in-time panel query too: very short runs may fall between Grafana's range steps.
            panel_queries.append(
                {
                    "refId": "counts",
                    "datasource": {"type": "prometheus", "uid": "inference-prom"},
                    "expr": f"inference_requests_total{{{label}}}",
                    "instant": True,
                    "range": False,
                }
            )
            body = {
                "from": str(int(start * 1000)),
                "to": str(math.ceil(end * 1000)),
                "queries": panel_queries,
            }
            frames = api(grafana + "/api/ds/query", body)["results"]
            assert all(
                r.get("status", 200) == 200 and not r.get("error")
                for r in frames.values()
            ), frames
            assert (
                frames["counts"]["frames"]
                and frames["counts"]["frames"][0]["data"]["values"][1]
            )
            records[name] = {
                "from": start,
                "to": end,
                "client": result,
                "prometheus": samples,
                "grafana": {"panels": refs, "request": body, "results": frames},
            }
            manifests.append(
                {"experiment": name, "from": start, "to": end, "series": len(samples)}
            )
            with gzip.open(work / f"{name}.json.gz", "wt") as partial:
                json.dump(
                    records[name], partial, separators=(",", ":"), allow_nan=False
                )
    with gzip.open(work / "observations.json.gz", "wt") as f:
        json.dump(records, f, separators=(",", ":"), allow_nan=False)
    (work / "windows.json").write_text(json.dumps(manifests, indent=2) + "\n")


if __name__ == "__main__":
    run()
