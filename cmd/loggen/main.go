// loggen writes realistic fake JSON logs for testing datatui.
//
//	go run ./cmd/loggen -rate 2000 | go run .
//	go run ./cmd/loggen -n 5000000 -rate 0 > big.jsonl
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"time"
)

func main() {
	rate := flag.Int("rate", 500, "lines per second (0 = as fast as possible)")
	n := flag.Int("n", 0, "stop after n lines (0 = forever)")
	format := flag.String("format", "json", "json | logfmt | mixed")
	back := flag.Duration("back", 0, "spread timestamps over this much past time (for files)")
	flag.Parse()

	w := bufio.NewWriterSize(os.Stdout, 1<<16)
	defer w.Flush()
	r := rand.New(rand.NewSource(time.Now().UnixNano()))
	services := []string{"api", "payments", "auth", "search", "worker"}
	paths := []string{"/api/v1/users", "/api/v1/orders", "/api/v1/cart", "/healthz", "/api/v1/search", "/login"}
	start := time.Now().Add(-*back)
	var step time.Duration
	if *n > 0 && *back > 0 {
		step = *back / time.Duration(*n)
	}
	var tick <-chan time.Time
	batch := 1
	if *rate > 0 {
		iv := time.Second / time.Duration(*rate)
		if iv < time.Millisecond {
			batch = int(time.Millisecond / iv)
			iv = time.Millisecond
		}
		tick = time.NewTicker(iv).C
	}
	// An incident: errors spike for a while.
	incident := func(t time.Time) bool { return t.Unix()%60 > 45 }

	for i := 0; *n == 0 || i < *n; {
		if tick != nil {
			<-tick
		}
		for b := 0; b < batch && (*n == 0 || i < *n); b++ {
			i++
			now := time.Now()
			if step > 0 {
				now = start.Add(time.Duration(i) * step)
			}
			svc := services[r.Intn(len(services))]
			lvl := "info"
			x := r.Float64()
			bad := incident(now)
			switch {
			case x < 0.02 || (bad && x < 0.12):
				lvl = "error"
			case x < 0.08 || (bad && x < 0.25):
				lvl = "warn"
			case x < 0.25:
				lvl = "debug"
			}
			rec := map[string]any{"ts": now.Format(time.RFC3339Nano), "level": lvl, "service": svc}
			switch lvl {
			case "error":
				switch r.Intn(4) {
				case 0:
					rec["msg"] = fmt.Sprintf("connection to db-%d.internal:5432 failed: timeout after %dms", r.Intn(3), 1000+r.Intn(4000))
				case 1:
					rec["msg"] = "payment declined by provider"
					rec["order_id"] = fmt.Sprintf("ord_%06d", r.Intn(999999))
					rec["provider"] = []string{"stripe", "adyen"}[r.Intn(2)]
				case 2:
					rec["msg"] = fmt.Sprintf("upstream %s returned 503", services[r.Intn(len(services))])
				default:
					rec["msg"] = "panic recovered"
					rec["error"] = map[string]any{"type": "NilPointer", "stack": "main.handler()\n\tmain.go:42"}
				}
			case "warn":
				rec["msg"] = fmt.Sprintf("slow request took %dms", 800+r.Intn(3000))
				rec["path"] = paths[r.Intn(len(paths))]
			case "debug":
				rec["msg"] = fmt.Sprintf("cache %s for key user:%d", []string{"hit", "miss"}[r.Intn(2)], r.Intn(5000))
			default:
				p := paths[r.Intn(len(paths))]
				rec["msg"] = "request completed"
				rec["method"] = []string{"GET", "GET", "GET", "POST", "PUT"}[r.Intn(5)]
				rec["path"] = p
				rec["status"] = []int{200, 200, 200, 201, 204, 404}[r.Intn(6)]
				rec["latency_ms"] = r.Intn(300)
				rec["user_id"] = r.Intn(2000)
			}
			rec["trace_id"] = fmt.Sprintf("%016x", r.Uint64())
			rec["pod"] = fmt.Sprintf("%s-7d9f8c6b5-%c%c%c", svc, 'a'+rune(r.Intn(3)), 'k', 'x'+rune(r.Intn(2)))

			out := *format
			if out == "mixed" {
				out = []string{"json", "json", "logfmt", "plain"}[r.Intn(4)]
			}
			switch out {
			case "logfmt":
				fmt.Fprintf(w, "ts=%s level=%s service=%s msg=%q trace_id=%s\n", rec["ts"], lvl, svc, rec["msg"], rec["trace_id"])
			case "plain":
				fmt.Fprintf(w, "%s [%s] %s: %s\n", now.Format("2006-01-02 15:04:05.000"), lvl, svc, rec["msg"])
			default:
				b, _ := json.Marshal(rec)
				w.Write(b)
				w.WriteByte('\n')
			}
		}
		if tick != nil {
			w.Flush()
		}
	}
}
