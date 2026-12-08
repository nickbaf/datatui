package query

import (
	"testing"
	"time"

	"github.com/nickbaf/datatui/internal/parse"
)

const benchLine = `{"ts":"2026-01-02T10:30:00.123Z","level":"error","msg":"upstream request failed: connection timeout to db-primary","service":"checkout","pod":"checkout-7d9f8b-x2k4p","trace_id":"4bf92f3577b34da6a3ce929d0e0e4736","user_id":42,"latency_ms":731,"http":{"method":"POST","path":"/api/v1/orders","status":504},"error":{"type":"Timeout","retries":3}}`

const benchLogfmt = `ts=2026-01-02T10:30:00.123Z level=error msg="upstream request failed: connection timeout" service=checkout pod=checkout-7d9f8b-x2k4p user_id=42 latency_ms=731 path=/api/v1/orders status=504`

func BenchmarkMatch(b *testing.B) {
	at := time.Date(2026, 1, 2, 10, 30, 0, 0, time.UTC)
	entries := map[string]*parse.Entry{
		"json":   parse.Parse(benchLine, "checkout", at),
		"logfmt": parse.Parse(benchLogfmt, "checkout", at),
	}
	queries := []struct{ name, q string }{
		{"text-hit", "timeout"},
		{"text-miss", "zebra"},
		{"text-upper", "TIMEOUT"},
		{"text-unicode-miss", "ärhus"},
		{"phrase", `"connection timeout"`},
		{"field-contains", "service:check"},
		{"field-equals", "user_id=42"},
		{"field-nested", "http.status=504"},
		{"field-list", "service:billing,payments,checkout"},
		{"numeric", "latency_ms>500"},
		{"level", "level>=warn"},
		{"time", "time>=2026-01-02T10:00:00Z"},
		{"regex", "/time(out|d out)/"},
		{"regex-case", "/Timeout/"},
		{"field-regex", `http.path:/^\/api\/v1/`},
		{"has", "has:trace_id"},
		{"negated", "-pod:canary"},
		{"combined", "level>=warn service:checkout latency_ms>500 -/health/"},
	}
	for ename, e := range entries {
		for _, qc := range queries {
			q, err := Parse(qc.q)
			if err != nil {
				b.Fatalf("%q: %v", qc.q, err)
			}
			b.Run(ename+"/"+qc.name, func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					q.Match(e)
				}
			})
		}
	}
}

func BenchmarkParse(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = Parse(`level>=warn service:checkout,billing latency_ms>500 -/health/ "db timeout"`)
	}
}
