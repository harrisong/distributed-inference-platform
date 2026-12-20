"""Summarize source-labelled values from a saved capture, without running services."""

import gzip
import json
import sys
from pathlib import Path


def series(case, metric, label=None, reduce=max):
    result = {}
    for row in case["prometheus"]:
        labels = row["metric"]
        if labels["__name__"] == metric:
            values = [float(value) for _, value in row["values"]]
            result[labels[label] if label else metric] = reduce(values)
    return result


def grafana_counts(case):
    result = {}
    for frame in case["grafana"]["results"]["counts"]["frames"]:
        field = frame["schema"]["fields"][1]
        result[field["labels"]["outcome"]] = frame["data"]["values"][1][-1]
    return result


if __name__ == "__main__":
    with gzip.open(Path(sys.argv[1]), "rt") as f:
        records = json.load(f)
    for name, case in records.items():
        counts = series(
            case, "inference_requests_total", "outcome", lambda items: items[-1]
        )
        via_grafana = grafana_counts(case)
        if counts != via_grafana and not name.startswith("restart-"):
            raise ValueError(f"{name}: mismatch {counts} vs {via_grafana}")
        print(
            name,
            json.dumps(
                {
                    "prometheus_last_outcomes": counts,
                    "grafana_instant_outcomes": via_grafana,
                    "prometheus_peak_depth": series(case, "inference_queue_depth"),
                    "prometheus_peak_streams": series(case, "inference_active_streams"),
                    "prometheus_worker_max_dispatches": series(
                        case, "inference_worker_seconds_count", "worker"
                    ),
                }
            ),
        )
