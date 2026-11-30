# Mongo index usage monitor #

Short-lived job, meant to run as a Kubernetes CronJob, that collects `$indexStats` for every collection in the given databases from **each replica-set member** (primary and secondaries report different counters) and pushes them to a SigNoz OTel collector over OTLP/HTTP.

Supports MongoDB 7 and 8 (including Atlas `mongodb+srv://` URIs) and Kubernetes `batch/v1` CronJob (1.34).

# How it works #

1. Connects with `MONGODB_URI` and runs `hello` to discover the members (`hosts` + `passives`).
2. Opens a direct connection to each member and reads `serverStatus` (uptime, version) and its role.
3. For each database in `MONGODB_DATABASES`, runs `$indexStats` on every collection (views and `system.*` are skipped).
4. Flushes the metrics to `OTelMetricsEndpoint` and exits. Exits non-zero if any member, collection or the flush failed (data from the members that worked is still sent).

# Configuration #

Environment variables:

 - `MONGODB_URI` (required) e.g. `mongodb+srv://user:pass@cluster.xxxx.mongodb.net/?authSource=admin`
 - `MONGODB_DATABASES` (required, comma-separated)
 - `OTelMetricsEndpoint` (required) `host:port` of the in-cluster SigNoz collector OTLP/HTTP receiver, e.g. `signoz-otel-collector.signoz.svc.cluster.local:4318` (plain HTTP, `/v1/metrics`)
 - `OTEL_SERVICE_NAME`, `OTEL_RESOURCE_ATTRIBUTES` (optional, read by the OTel SDK)

The Mongo user needs `clusterMonitor` (for `hello`, `serverStatus`, `$indexStats`) and `read` on the target databases (for `listCollections`).

# Metrics #

All are gauges holding the value MongoDB reported at the time of the run.

| Metric | Unit | Attributes |
|---|---|---|
| `mongodb.index.accesses` | `{access}` | `replica_set`, `host`, `role`, `db`, `collection`, `index` |
| `mongodb.index.accesses_since` | `s` (Unix time) | same as above |
| `mongodb.server.uptime` | `s` | `replica_set`, `host`, `role`, `version` |

Counters are per node and reset when the node restarts (e.g. Atlas maintenance or version upgrade) or the index is rebuilt. To get usage over a period, take the difference of `mongodb.index.accesses` per `host` between runs and ignore intervals where `mongodb.server.uptime` dropped or `mongodb.index.accesses_since` changed. Key series by `host`, not `role`, because roles swap on failover.

# Deploy #

```sh
docker build -t <registry>/mongo-rs-monitor:<tag> .
kubectl create secret generic mongo-index-stats --from-literal=uri='mongodb+srv://...'
kubectl apply -f k8s/cronjob.yaml   # set image, MONGODB_DATABASES and OTelMetricsEndpoint first
```
