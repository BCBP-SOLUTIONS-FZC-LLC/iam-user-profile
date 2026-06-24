#!/usr/bin/env python3
"""
Check event usage signals from CloudWatch metrics.

For each event type found in internal/eventschema/ queries a CloudWatch
metric to determine whether the event has been published in the last
--lookback days.  Events with no activity are classified as NEVER_SEEN;
events that have activity but not within --cold days are classified as COLD.
Both are candidates for deprecation / retirement via the x-lifecycle process
enforced by check-schema-lifecycle.py.

This script never blocks CI — it always exits 0.  Warnings are printed for
NEVER_SEEN and COLD events, and a JSON metrics file is written for the Emit
metrics step to forward to CloudWatch and Prometheus.

Usage:
  python3 scripts/check-event-usage.py \\
    --schema-dir internal/eventschema \\
    --namespace  BCBP/UserProfile \\
    --metric-name EventsPublished        (default) \\
    --dimension   EventType              (default) \\
    --lookback    30                     (days, default) \\
    --cold        7                      (cold-threshold days, default) \\
    --output      /tmp/schema-usage-metrics.json \\
    --region      ap-south-1

Metric contract
───────────────
The service must emit a CloudWatch metric with these characteristics:
  Namespace : <USAGE_METRIC_NAMESPACE>     e.g. BCBP/UserProfile
  MetricName: <USAGE_METRIC_NAME>          e.g. EventsPublished
  Dimension : <USAGE_METRIC_DIMENSION>=<event_type>
                                           e.g. EventType=user.updated
  Unit      : Count (Sum statistic is used)

If your service already emits per-event publish counts under a different
namespace / metric / dimension, configure those via the corresponding
GitHub environment variables (USAGE_METRIC_NAMESPACE, USAGE_METRIC_NAME,
USAGE_METRIC_DIMENSION) — no code changes required.

IAM requirement: cloudwatch:GetMetricStatistics on the namespace ARN.

Exit codes: always 0.
"""

import argparse
import glob
import json
import os
import sys
from datetime import datetime, timedelta, timezone

try:
    import boto3
    from botocore.exceptions import ClientError, NoCredentialsError
except ImportError:
    print(
        "  ⚠  boto3 not available — skipping event usage check (non-fatal)",
        file=sys.stderr,
    )
    sys.exit(0)


_W = 32  # column width for event-type name in output table


def scan_event_types(schema_dir):
    """Return sorted list of event type names from *.json filenames."""
    files = sorted(glob.glob(os.path.join(schema_dir, "*.json")))
    return [os.path.splitext(os.path.basename(f))[0] for f in files]


def query_event(cw, namespace, metric_name, dimension, event_type, start, end):
    """Query CloudWatch for event activity.

    Returns (total_count, latest_nonzero_datetime_or_None, error_string_or_None).
    Uses 1-day periods so we can determine the exact last-seen date.
    """
    try:
        resp = cw.get_metric_statistics(
            Namespace=namespace,
            MetricName=metric_name,
            Dimensions=[{"Name": dimension, "Value": event_type}],
            StartTime=start,
            EndTime=end,
            Period=86400,  # 1-day buckets for last-seen resolution
            Statistics=["Sum"],
        )
    except (ClientError, NoCredentialsError) as exc:
        return None, None, str(exc)

    datapoints = resp.get("Datapoints", [])
    nonzero = [dp for dp in datapoints if dp.get("Sum", 0) > 0]
    total = int(sum(dp["Sum"] for dp in nonzero))
    latest = max((dp["Timestamp"] for dp in nonzero), default=None)
    return total, latest, None


def probe_metric_exists(cw, namespace, metric_name, dimension, event_type):
    """
    Check whether the CloudWatch metric series EXISTS, regardless of its value.

    CloudWatch never returns zero-valued datapoints from GetMetricStatistics, so
    a zero total alone cannot distinguish "metric emitted but always zero" from
    "metric never emitted / wrong namespace or dimension".  ListMetrics resolves
    this: if the series appears in the metric catalogue the event type is known
    to CloudWatch, meaning the producer has emitted it at least once (ever).

    Returns:
      True  — series exists → NEVER_SEEN_CONFIRMED (genuine zero traffic)
      False — series absent → NEVER_SEEN_UNCERTAIN (may be config mismatch)
      None  — ListMetrics call failed → treat as uncertain
    """
    try:
        resp = cw.list_metrics(
            Namespace=namespace,
            MetricName=metric_name,
            Dimensions=[{"Name": dimension, "Value": event_type}],
        )
        return len(resp.get("Metrics", [])) > 0
    except (ClientError, NoCredentialsError):
        return None


def days_ago(dt, now):
    if dt is None:
        return None
    return max(0, int((now - dt).total_seconds() / 86400))


def write_output(path, events, unused_count, cold_count, uncertain_count=0, usage_status="ok"):
    """Write the metrics JSON file.

    usage_status values:
      "ok"          — all CloudWatch queries returned data (or zero-count results)
      "partial"     — some queries succeeded, at least one returned a CW error
      "unavailable" — CloudWatch client failed to initialise, or all queries errored
    """
    payload = {
        "usage_status": usage_status,
        "unused_count": unused_count,
        "cold_count": cold_count,
        "uncertain_count": uncertain_count,
        "events": events,
    }
    try:
        with open(path, "w") as fh:
            json.dump(payload, fh)
        print(f"  ·  metrics written → {path}  (usage_status={usage_status})")
    except OSError as exc:
        print(f"  ⚠  could not write {path}: {exc} (non-fatal)", file=sys.stderr)


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--schema-dir",   default="internal/eventschema")
    ap.add_argument("--namespace",    required=True,
                    help="CloudWatch namespace for event publish metrics")
    ap.add_argument("--metric-name",  default="EventsPublished",
                    help="CloudWatch metric name (default: EventsPublished)")
    ap.add_argument("--dimension",    default="EventType",
                    help="Dimension key for event type (default: EventType)")
    ap.add_argument("--lookback",     type=int, default=30,
                    help="Days to look back for activity (default: 30)")
    ap.add_argument("--cold",         type=int, default=7,
                    help="Days without activity that classify an event as COLD (default: 7)")
    ap.add_argument("--output",       required=True,
                    help="Path for JSON metrics output file")
    ap.add_argument("--region",       default="ap-south-1",
                    help="AWS region (default: ap-south-1)")
    args = ap.parse_args()

    event_types = scan_event_types(args.schema_dir)
    if not event_types:
        print("  ·  No event schema files found — nothing to assess.")
        write_output(args.output, [], 0, 0)
        return

    now   = datetime.now(tz=timezone.utc)
    start = now - timedelta(days=args.lookback)

    try:
        cw = boto3.client("cloudwatch", region_name=args.region)
    except Exception as exc:  # noqa: BLE001
        print(
            f"  ⚠  CloudWatch client initialisation failed: {exc}\n"
            f"  ·  usage_status=unavailable — bridge enforcement will be skipped for this run"
        )
        stub_events = [{"name": et, "status": "UNKNOWN", "count": 0,
                        "last_seen_days_ago": None} for et in event_types]
        write_output(args.output, stub_events, 0, 0, usage_status="unavailable")
        return

    print(
        f"── Event usage  (lookback {args.lookback}d,  cold ≥ {args.cold}d) "
        f"────────────────────────"
    )
    print(f"   Namespace  : {args.namespace}")
    print(f"   Metric     : {args.metric_name}  [{args.dimension}=<event>]")
    print()

    results        = []
    unused_count   = 0
    cold_count     = 0
    uncertain_count = 0
    error_count    = 0   # per-event CloudWatch query failures

    for event_type in event_types:
        total, latest_dt, err = query_event(
            cw, args.namespace, args.metric_name,
            args.dimension, event_type, start, now,
        )

        if err is not None:
            error_count += 1
            print(f"  ⚠  {event_type:<{_W}}  UNKNOWN    (CloudWatch error — {err})")
            results.append({
                "name": event_type,
                "status": "UNKNOWN",
                "count": 0,
                "last_seen_days_ago": None,
            })
            continue

        last_seen = days_ago(latest_dt, now)

        if total == 0:
            # Distinguish confirmed zero-traffic from a possible metric config issue.
            # probe_metric_exists() uses ListMetrics: if the series is in the catalogue
            # the producer has emitted it before (even if not in the lookback window).
            series_exists = probe_metric_exists(
                cw, args.namespace, args.metric_name, args.dimension, event_type
            )
            if series_exists is True:
                status = "NEVER_SEEN_CONFIRMED"
                unused_count += 1
                print(
                    f"  ○  {event_type:<{_W}}  NEVER_SEEN_CONFIRMED"
                    f"   metric series exists; 0 events in {args.lookback}d"
                )
            else:
                # series_exists is False (series absent) or None (ListMetrics failed)
                # Either way we cannot confirm genuine zero traffic.
                status = "NEVER_SEEN_UNCERTAIN"
                uncertain_count += 1
                reason = (
                    "series not found in CloudWatch catalogue — verify USAGE_METRIC_NAMESPACE,"
                    " USAGE_METRIC_NAME, and USAGE_METRIC_DIMENSION are correct"
                    if series_exists is False
                    else "ListMetrics call failed — cannot determine if series exists"
                )
                print(f"  ?  {event_type:<{_W}}  NEVER_SEEN_UNCERTAIN   ({reason})")
        elif last_seen is not None and last_seen >= args.cold:
            status = "COLD"
            cold_count += 1
            print(
                f"  ~  {event_type:<{_W}}  COLD         "
                f"{total:,} events,  last seen {last_seen}d ago"
            )
        else:
            status = "ACTIVE"
            last_label = f"{last_seen}d ago" if last_seen else "today"
            print(
                f"  ✔  {event_type:<{_W}}  ACTIVE       "
                f"{total:,} events,  last seen {last_label}"
            )

        results.append({
            "name": event_type,
            "status": status,
            "count": total,
            "last_seen_days_ago": last_seen,
        })

    print()

    never_seen  = [r for r in results if r["status"] == "NEVER_SEEN_CONFIRMED"]
    uncertain   = [r for r in results if r["status"] == "NEVER_SEEN_UNCERTAIN"]
    cold_list   = [r for r in results if r["status"] == "COLD"]

    if uncertain:
        print(
            f"  ?  {len(uncertain)} event(s) with UNCERTAIN usage — metric series not found"
            f" in CloudWatch catalogue. Verify:"
        )
        for r in uncertain:
            print(f"       {r['name']}")
        print(
            f"     Check USAGE_METRIC_NAMESPACE / USAGE_METRIC_NAME / USAGE_METRIC_DIMENSION.\n"
            f"     These events are NOT counted as unused — enforcement is suppressed."
        )
        print()

    if never_seen:
        print(
            f"  ⚠  {len(never_seen)} event(s) with no activity in the last {args.lookback}d"
            f" — candidates for retirement:"
        )
        for r in never_seen:
            print(
                f"       {r['name']}"
                f"  →  add x-lifecycle: {{status: deprecated, deprecated-by: <replacement>}}"
                f" in api/asyncapi.yaml"
            )
        print(
            f"  ·  If NEVER_SEEN is a CloudWatch false negative (CW delay, namespace migration,\n"
            f"     dimension mismatch), add a temporary override to api/asyncapi.yaml:\n"
            f"       x-usage-override:\n"
            f"         status: active-override\n"
            f"         reason: \"<why CW data is missing>\"\n"
            f"         until:  YYYY-MM-DD  # remove after CW data normalises\n"
            f"     check-usage-lifecycle-bridge.py will then skip NEVER_SEEN enforcement\n"
            f"     for that event until the date passes."
        )
        print()

    if cold_list:
        print(
            f"  ·  {len(cold_list)} event(s) cold (last seen ≥ {args.cold}d ago)"
            f" — verify consumers are still active:"
        )
        for r in cold_list:
            print(f"       {r['name']}  (last seen {r['last_seen_days_ago']}d ago)")
        print()

    if not never_seen and not cold_list:
        print(f"  ✓  all events active within the last {args.cold}d")

    # Determine usage_status from per-event error rate.
    total_events = len(event_types)
    if error_count == 0:
        usage_status = "ok"
    elif error_count >= total_events:
        usage_status = "unavailable"
        print(
            f"  ⚠  All {total_events} CloudWatch queries failed — "
            f"usage_status=unavailable  (bridge enforcement skipped)"
        )
    else:
        usage_status = "partial"
        print(
            f"  ⚠  {error_count}/{total_events} CloudWatch queries failed — "
            f"usage_status=partial  (bridge enforcement proceeds on available data)"
        )

    write_output(args.output, results, unused_count, cold_count,
                 uncertain_count=uncertain_count, usage_status=usage_status)


if __name__ == "__main__":
    main()
