# deploy/monitoring

| File | What it is |
|---|---|
| `app-alerts.yml` | Flat copy of the Helm `PrometheusRule` (`deploy/helm/templates/prometheusrule.yaml`) — same rules, for Prometheus setups without the operator. Keep the two in sync; `promtool check rules app-alerts.yml` must pass. |
| `schema-registry-alerts.yml` | Glue Schema Registry alerts (see `docs/runbook-schema-registry.md`). |
| `prometheus-adapter-rule.yaml` | prometheus-adapter rule exposing `platform_http_requests_per_second` to the custom metrics API — the input of the Helm HPA's optional RPS metric. |

## Enabling RPS-based autoscaling

The chart's HPA scales on CPU and memory. The per-pod RPS metric is opt-in
(`autoscaling.targetRPSPerReplica`, default `0` = off) because it depends on
prometheus-adapter:

1. Install [prometheus-adapter](https://github.com/kubernetes-sigs/prometheus-adapter)
   pointed at the Prometheus that scrapes this service (`serviceMonitor.enabled: true`).
2. Merge the rule in `prometheus-adapter-rule.yaml` into the adapter's
   ConfigMap (do not replace an existing one) and restart the adapter.
3. Verify the metric is served for this service's pods:

   ```sh
   kubectl get --raw /apis/custom.metrics.k8s.io/v1beta1 | jq -r '.resources[].name' | grep requests_per_second
   kubectl get --raw "/apis/custom.metrics.k8s.io/v1beta1/namespaces/<ns>/pods/*/platform_http_requests_per_second" | jq '.items | length'
   ```

4. Only then set `autoscaling.targetRPSPerReplica` (e.g. `500`) and upgrade.
   Check `kubectl describe hpa <release>` shows the Pods metric with a current
   value and no `FailedGetPodsMetric` events.

**Why the order matters:** the HPA does not fall back to CPU/memory when one
metric is unavailable. It keeps scaling *up* on the metrics it can read but
refuses to scale *down*, so after the first spike the Deployment would stay at
`maxReplicas` indefinitely.
