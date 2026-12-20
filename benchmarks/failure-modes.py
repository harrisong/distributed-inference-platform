"""Run against local, temporary processes: python3 benchmarks/failure-modes.py"""

import concurrent.futures as futures
import contextlib
import http.client
import json
import platform
import subprocess
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from experiments import Stack, chat_path, clock, payload, poll, registry, request


def call(stack, path=chat_path, body=None):
    start = clock()
    with request(stack.origin, path, body if body is not None else payload()) as res:
        return dict(
            status=res.status,
            body=res.read().decode(),
            ms=round((clock() - start) * 1000, 2),
            request_id=res.headers.get("X-Request-ID"),
        )


def worker_faults(directory, cleanup, stack_factory=Stack):
    stack = stack_factory(
        directory, cleanup, "-request-deadline", "400ms", "-heartbeat-timeout", "10s"
    )
    healthy = False
    mode = "normal"
    dispatched = 0

    class Backend(BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass

        def do_GET(self):
            self.send_response(204 if healthy else 503)
            self.end_headers()

        def do_POST(self):
            nonlocal dispatched
            dispatched += 1
            fault = mode
            self.rfile.read(int(self.headers["Content-Length"]))
            if fault == "before_headers_timeout":
                time.sleep(0.7)
            status = {"upstream_429": 429, "upstream_500": 500}.get(fault, 200)
            self.send_response(status)
            self.send_header(
                "Content-Type",
                "text/event-stream"
                if fault == "midstream_timeout"
                else "application/json",
            )
            if fault == "truncated_json":
                self.send_header("Content-Length", "80")
            self.end_headers()
            try:
                if fault == "midstream_timeout":
                    self.wfile.write(b"data: first\n\n")
                    self.wfile.flush()
                    time.sleep(0.7)
                    self.wfile.write(b"data: [DONE]\n\n")
                else:
                    self.wfile.write(
                        {
                            "truncated_json": b'{"choices":',
                            "wrong_shape": b'{"notice":"maintenance"}',
                        }.get(fault, b'{"choices":[]}')
                    )
            except (BrokenPipeError, ConnectionResetError):
                pass

    server = ThreadingHTTPServer(("127.0.0.1", 0), Backend)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    cleanup.callback(server.server_close)
    cleanup.callback(server.shutdown)
    registration = dict(
        id="fixture", model="mock", url=f"http://127.0.0.1:{server.server_port}"
    )
    results = {}
    results["empty_registry"] = call(stack)
    results["unready_registration"] = call(stack, registry, registration)
    assert results["empty_registry"]["status"] == results["unready_registration"][
        "status"
    ] == 503 and not stack.state("fixture")
    healthy = True
    assert call(stack, registry, registration)["status"] == 204
    results["unknown_model"] = call(stack, body=dict(payload(), model="absent"))
    results["no_stream_capability"] = call(stack, body=payload(True))
    healthy = False
    results["live_heartbeat_failed_probe"] = call(
        stack, registry + "/fixture/heartbeat", {}
    )
    results["after_failed_probe"] = call(stack)
    assert stack.state("fixture") == "UNHEALTHY" and dispatched == 0
    healthy = True
    assert (
        call(stack, registry + "/fixture/heartbeat", {})["status"] == 204
        and stack.state("fixture") == "READY"
    )
    assert call(stack, registry, dict(registration, streaming=True))["status"] == 204
    for mode, expected in [
        ("upstream_429", 502),
        ("upstream_500", 502),
        ("truncated_json", 502),
        ("wrong_shape", 200),
        ("before_headers_timeout", 504),
        ("wrong_stream_type", 502),
        ("midstream_timeout", 200),
    ]:
        result = call(
            stack, body=payload(mode in ("wrong_stream_type", "midstream_timeout"))
        )
        poll(lambda: stack.status()["workers"][0]["in_flight"] == 0)
        result["worker_state"] = stack.state("fixture")
        results[mode] = result
        assert result["status"] == expected and result["worker_state"] == "READY", (
            result
        )
    assert results["midstream_timeout"]["body"] == "data: first\n\n"
    assert (
        results["unknown_model"]["status"] == 404
        and results["no_stream_capability"]["status"] == 503
    )
    assert (
        results["after_failed_probe"]["status"]
        == results["live_heartbeat_failed_probe"]["status"]
        == 503
    )
    results["request_counters"] = [
        line
        for line in stack.metrics().splitlines()
        if line.startswith("inference_requests_total{")
    ]
    return results


def queued_transitions(directory, cleanup, stack_factory=Stack):
    stack = stack_factory(directory, cleanup, "-worker-concurrency", "1", "-queue-wait", "3s")
    stack.worker("sole", "900ms")
    answers = {}
    with futures.ThreadPoolExecutor(2) as pool:
        active = pool.submit(stack.chat)
        poll(lambda: stack.status()["workers"][0]["in_flight"] == 1)
        addr = stack.origin.removeprefix("http://")
        client = http.client.HTTPConnection(addr, timeout=4)
        client.request(
            "POST",
            chat_path,
            json.dumps(payload()),
            {"Content-Type": "application/json"},
        )
        poll(lambda: stack.status()["queue_depth"] == 1)
        client.close()
        poll(lambda: stack.status()["queue_depth"] == 0)
        answers["cancelled_waiter"] = {
            "depth_after_close": 0,
            "active_request": active.result(),
            "dispatch_counts": stack.counts(),
        }
        assert stack.counts() == {"sole": 1}
        active = pool.submit(stack.chat)
        poll(lambda: stack.status()["workers"][0]["in_flight"] == 1)
        waiting = pool.submit(stack.chat)
        poll(lambda: stack.status()["queue_depth"] == 1)
        replacement = stack.status()["workers"][0]
        reg = {k: replacement[k] for k in ("id", "url", "model", "streaming")}
        answers["busy_reregistration"] = call(stack, registry, reg)
        assert answers["busy_reregistration"]["status"] == 409
        assert call(stack, registry + "/sole/drain", {})["status"] == 204
        answers["queued_at_drain"] = {
            "waiting": waiting.result(),
            "active": active.result(),
            "final_state": stack.state("sole"),
            "dispatch_counts": stack.counts(),
        }
        assert (
            answers["queued_at_drain"]["waiting"]["status"] == 503
            and stack.counts() == {"sole": 2}
            and stack.state("sole") == "STOPPED"
        )
    return answers


def restart(directory, cleanup, stack_factory=Stack):
    stack = stack_factory(directory, cleanup, "-worker-concurrency", "1")
    stack.worker("busy", "1s")
    stack.worker("retired", "10ms")
    assert call(stack, registry + "/retired/drain", {})["status"] == 204

    def attempt():
        try:
            return stack.chat()
        except (http.client.RemoteDisconnected, ConnectionResetError) as e:
            return {"transport_error": type(e).__name__}

    with futures.ThreadPoolExecutor(2) as pool:
        jobs = [pool.submit(attempt) for _ in range(2)]
        poll(lambda: stack.status()["queue_depth"] == 1)
        before = stack.status()
        stack.gateway.kill()
        stack.gateway.wait()
        lost = [job.result() for job in jobs]
    start = clock()
    stack.gateway = stack.start(
        "gateway",
        "-listen",
        stack.origin.removeprefix("http://"),
        "-worker-concurrency",
        "1",
    )
    poll(lambda: stack.status() is not None)
    initial = stack.status()
    poll(lambda: stack.status()["ready"] == 2)
    recovery = clock() - start
    before_probes = stack.counts()
    probes = [stack.chat(), stack.chat()]
    assert (
        all("transport_error" in r for r in lost)
        and not before_probes
        and stack.counts() == {"busy": 1, "retired": 1}
    )
    return dict(
        before=before,
        lost_clients=lost,
        first_snapshot=initial,
        both_ready_after_seconds=recovery,
        counts_before_new_probes=before_probes,
        probes=probes,
        counts_after=stack.counts(),
    )


if __name__ == "__main__":
    result = {
        "system": platform.platform(),
        "go": subprocess.check_output(["go", "version"], text=True).strip(),
        "trials": [],
    }
    with tempfile.TemporaryDirectory() as directory:
        for name in ("worker", "gateway"):
            subprocess.run(
                ["go", "build", "-o", directory + "/" + name, "./cmd/" + name],
                check=True,
            )
        for _ in range(3):
            trial = {}
            for fn in (worker_faults, queued_transitions, restart):
                with contextlib.ExitStack() as cleanup:
                    trial[fn.__name__] = fn(directory, cleanup)
            result["trials"].append(trial)
    print(json.dumps(result, indent=2))
