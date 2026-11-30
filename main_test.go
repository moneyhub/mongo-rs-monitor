package main

import (
	"context"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestRecord(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	g, err := newGauges(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	since := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	primary := node{rs: "rs0", host: "a:27017", role: "primary", version: "8.0.4", uptime: 3600}
	secondary := node{rs: "rs0", host: "b:27017", role: "secondary", version: "8.0.4", uptime: 60}

	g.recordNode(ctx, primary)
	g.recordNode(ctx, secondary)
	g.recordIndexes(ctx, primary, "app", "users", []indexStat{{Name: "_id_", Accesses: accesses{Ops: 42, Since: since}}})
	g.recordIndexes(ctx, secondary, "app", "users", []indexStat{{Name: "_id_", Accesses: accesses{Ops: 7, Since: since}}})

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatal(err)
	}
	got := map[string]map[string]int64{}
	for _, m := range rm.ScopeMetrics[0].Metrics {
		got[m.Name] = map[string]int64{}
		for _, dp := range m.Data.(metricdata.Gauge[int64]).DataPoints {
			host, _ := dp.Attributes.Value("host")
			got[m.Name][host.AsString()] = dp.Value
			if m.Name == "mongodb.index.accesses" {
				for _, k := range []attribute.Key{"replica_set", "role", "db", "collection", "index"} {
					if !dp.Attributes.HasValue(k) {
						t.Errorf("%s missing attribute %s", m.Name, k)
					}
				}
			}
		}
	}

	want := map[string]map[string]int64{
		"mongodb.server.uptime":        {"a:27017": 3600, "b:27017": 60},
		"mongodb.index.accesses":       {"a:27017": 42, "b:27017": 7},
		"mongodb.index.accesses_since": {"a:27017": since.Unix(), "b:27017": since.Unix()},
	}
	for name, hosts := range want {
		for host, v := range hosts {
			if got[name][host] != v {
				t.Errorf("%s{host=%s} = %d, want %d", name, host, got[name][host], v)
			}
		}
	}
}
