package main

import (
	"context"
	"log"
	"os"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
)

type node struct {
	rs, host, role, version string
	uptime                  int64
}

type accesses struct {
	Ops   int64     `bson:"ops"`
	Since time.Time `bson:"since"`
}

type indexStat struct {
	Name     string   `bson:"name"`
	Accesses accesses `bson:"accesses"`
}

type hello struct {
	SetName           string   `bson:"setName"`
	Hosts             []string `bson:"hosts"`
	Passives          []string `bson:"passives"`
	IsWritablePrimary bool     `bson:"isWritablePrimary"`
	Secondary         bool     `bson:"secondary"`
}

type gauges struct {
	uptime, accesses, since metric.Int64Gauge
}

func newGauges(m metric.Meter) (g gauges, err error) {
	if g.uptime, err = m.Int64Gauge("mongodb.server.uptime", metric.WithUnit("s"), metric.WithDescription("Seconds since the mongod process started; a drop means index counters were reset")); err != nil {
		return
	}
	if g.accesses, err = m.Int64Gauge("mongodb.index.accesses", metric.WithUnit("{access}"), metric.WithDescription("$indexStats accesses.ops on this node")); err != nil {
		return
	}
	g.since, err = m.Int64Gauge("mongodb.index.accesses_since", metric.WithUnit("s"), metric.WithDescription("$indexStats accesses.since as Unix seconds"))
	return
}

func (g gauges) recordNode(ctx context.Context, n node) {
	g.uptime.Record(ctx, n.uptime, metric.WithAttributes(
		attribute.String("replica_set", n.rs),
		attribute.String("host", n.host),
		attribute.String("role", n.role),
		attribute.String("version", n.version),
	))
}

func (g gauges) recordIndexes(ctx context.Context, n node, db, coll string, stats []indexStat) {
	for _, s := range stats {
		attrs := metric.WithAttributes(
			attribute.String("replica_set", n.rs),
			attribute.String("host", n.host),
			attribute.String("role", n.role),
			attribute.String("db", db),
			attribute.String("collection", coll),
			attribute.String("index", s.Name),
		)
		g.accesses.Record(ctx, s.Accesses.Ops, attrs)
		g.since.Record(ctx, s.Accesses.Since.Unix(), attrs)
	}
}

// collectNode records uptime and index stats for one member over a direct connection.
func collectNode(ctx context.Context, g gauges, base *options.ClientOptions, host string, dbs []string) bool {
	opts := options.Client().SetHosts([]string{host}).SetDirect(true).SetTLSConfig(base.TLSConfig)
	if base.Auth != nil {
		opts.SetAuth(*base.Auth)
	}
	client, err := mongo.Connect(opts)
	if err != nil {
		log.Printf("[ERROR] %s: connect: %v", host, err)
		return false
	}
	defer client.Disconnect(ctx)
	admin := client.Database("admin")

	var h hello
	if err := admin.RunCommand(ctx, bson.D{{Key: "hello", Value: 1}}).Decode(&h); err != nil {
		log.Printf("[ERROR] %s: hello: %v", host, err)
		return false
	}
	var ss struct {
		Uptime  float64 `bson:"uptime"`
		Version string  `bson:"version"`
	}
	if err := admin.RunCommand(ctx, bson.D{{Key: "serverStatus", Value: 1}}).Decode(&ss); err != nil {
		log.Printf("[ERROR] %s: serverStatus: %v", host, err)
		return false
	}
	n := node{rs: h.SetName, host: host, role: "other", version: ss.Version, uptime: int64(ss.Uptime)}
	if h.IsWritablePrimary {
		n.role = "primary"
	} else if h.Secondary {
		n.role = "secondary"
	}
	g.recordNode(ctx, n)

	ok := true
	for _, dbName := range dbs {
		db := client.Database(dbName)
		colls, err := db.ListCollectionNames(ctx, bson.D{{Key: "type", Value: "collection"}})
		if err != nil {
			log.Printf("[ERROR] %s: listCollections %s: %v", host, dbName, err)
			ok = false
			continue
		}
		for _, coll := range colls {
			if strings.HasPrefix(coll, "system.") {
				continue
			}
			var stats []indexStat
			cur, err := db.Collection(coll).Aggregate(ctx, mongo.Pipeline{{{Key: "$indexStats", Value: bson.D{}}}})
			if err == nil {
				err = cur.All(ctx, &stats)
			}
			if err != nil {
				log.Printf("[ERROR] %s: $indexStats %s.%s: %v", host, dbName, coll, err)
				ok = false
				continue
			}
			g.recordIndexes(ctx, n, dbName, coll, stats)
		}
	}
	log.Printf("[INFO] %s (%s): uptime %ds, %d dbs collected", host, n.role, n.uptime, len(dbs))
	return ok
}

func run(ctx context.Context, uri string, dbs []string, g gauges) bool {
	base := options.Client().ApplyURI(uri)
	seed, err := mongo.Connect(base)
	if err != nil {
		log.Printf("[ERROR] connect: %v", err)
		return false
	}
	defer seed.Disconnect(ctx)

	var h hello
	if err := seed.Database("admin").RunCommand(ctx, bson.D{{Key: "hello", Value: 1}}).Decode(&h); err != nil {
		log.Printf("[ERROR] hello: %v", err)
		return false
	}
	ok := true
	for _, host := range append(h.Hosts, h.Passives...) {
		ok = collectNode(ctx, g, base, host, dbs) && ok
	}
	return ok
}

func main() {
	uri, endpoint := os.Getenv("MONGODB_URI"), os.Getenv("OTelMetricsEndpoint")
	var dbs []string
	for _, d := range strings.Split(os.Getenv("MONGODB_DATABASES"), ",") {
		if d = strings.TrimSpace(d); d != "" {
			dbs = append(dbs, d)
		}
	}
	if uri == "" || endpoint == "" || len(dbs) == 0 {
		log.Fatalln("[FATAL] MONGODB_URI, MONGODB_DATABASES and OTelMetricsEndpoint must be set")
	}

	ctx := context.Background()
	exp, err := otlpmetrichttp.New(ctx, otlpmetrichttp.WithEndpoint(endpoint), otlpmetrichttp.WithInsecure())
	if err != nil {
		log.Fatalf("[FATAL] OTLP exporter: %v", err)
	}
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exp)))
	g, err := newGauges(provider.Meter("mongo-rs-monitor"))
	if err != nil {
		log.Fatalf("[FATAL] gauges: %v", err)
	}

	ok := run(ctx, uri, dbs, g)

	shutdownCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := provider.Shutdown(shutdownCtx); err != nil {
		log.Printf("[ERROR] flushing metrics to %s: %v", endpoint, err)
		ok = false
	}
	if !ok {
		os.Exit(1)
	}
	log.Println("[INFO] metrics flushed")
}
