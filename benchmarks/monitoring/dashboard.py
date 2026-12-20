"""Install a read-only-in-practice results view in the disposable Grafana instance."""

import json
from capture import api, grafana, work

windows = json.loads((work / "windows.json").read_text())
panels = [
    (
        "Burst: peak queue depth",
        'max_over_time(inference_queue_depth{experiment="overload"}[$__range])',
        "waiting",
    ),
    (
        "Burst: admission rejections",
        'last_over_time(inference_admission_rejections_total{experiment="overload"}[$__range])',
        "{{reason}}",
    ),
    (
        "Worker kill: completed dispatches",
        'last_over_time(inference_worker_seconds_count{experiment="failure"}[$__range])',
        "{{worker}}",
    ),
    (
        "Worker kill: client outcomes",
        'last_over_time(inference_requests_total{experiment="failure"}[$__range])',
        "{{outcome}}",
    ),
    (
        "Controlled stream: peak open streams",
        'max_over_time(inference_active_streams{experiment="streaming"}[$__range])',
        "streams",
    ),
    (
        "Backend faults: completed handlers (trial 1)",
        'last_over_time(inference_requests_total{experiment="worker_faults-1"}[$__range])',
        "{{outcome}}",
    ),
]
dashboard = {
    "uid": "experiment-evidence",
    "title": "Inference experiments · observed samples",
    "schemaVersion": 40,
    "time": {
        "from": int(windows[0]["from"] * 1000),
        "to": int(windows[-1]["to"] * 1000),
    },
    "panels": [],
}
for i, (title, expr, legend) in enumerate(panels):
    dashboard["panels"].append(
        {
            "id": i + 1,
            "title": title,
            "type": "stat",
            "datasource": {"uid": "inference-prom", "type": "prometheus"},
            "gridPos": {"x": (i % 2) * 12, "y": (i // 2) * 6, "w": 12, "h": 6},
            "targets": [
                {
                    "refId": "A",
                    "expr": expr,
                    "instant": True,
                    "range": False,
                    "legendFormat": legend,
                }
            ],
            "options": {
                "textMode": "value_and_name",
                "colorMode": "value",
                "graphMode": "none",
                "reduceOptions": {"calcs": ["lastNotNull"]},
            },
        }
    )
print(
    api(grafana + "/api/dashboards/db", {"dashboard": dashboard, "overwrite": True})[
        "url"
    ]
)
