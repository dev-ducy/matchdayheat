package ingest

import (
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"
)

// Metrics is a handful of counters in Prometheus text format. It is written
// by hand to avoid pulling in a client library for five numbers.
type Metrics struct {
	mu       sync.Mutex
	upstream map[[2]string]int64 // {kind, result}
	details  map[string]int64    // result
	lastTick time.Time
}

func NewMetrics() *Metrics {
	return &Metrics{upstream: map[[2]string]int64{}, details: map[string]int64{}}
}

func result(err error) string {
	if err != nil {
		return "error"
	}
	return "ok"
}

// Upstream records one request to the provider.
func (m *Metrics) Upstream(kind string, err error) {
	m.mu.Lock()
	m.upstream[[2]string{kind, result(err)}]++
	m.mu.Unlock()
}

func (m *Metrics) detail(err error) {
	m.mu.Lock()
	m.details[result(err)]++
	m.mu.Unlock()
}

func (m *Metrics) tick(at time.Time) {
	m.mu.Lock()
	m.lastTick = at
	m.mu.Unlock()
}

// LastTick is when the scheduler last completed a round.
func (m *Metrics) LastTick() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.lastTick
}

func (m *Metrics) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")

	fmt.Fprintln(w, "# TYPE matchdayheat_upstream_requests_total counter")
	keys := make([][2]string, 0, len(m.upstream))
	for k := range m.upstream {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i][0]+keys[i][1] < keys[j][0]+keys[j][1] })
	for _, k := range keys {
		fmt.Fprintf(w, "matchdayheat_upstream_requests_total{kind=%q,result=%q} %d\n", k[0], k[1], m.upstream[k])
	}

	fmt.Fprintln(w, "# TYPE matchdayheat_details_processed_total counter")
	for _, r := range []string{"error", "ok"} {
		fmt.Fprintf(w, "matchdayheat_details_processed_total{result=%q} %d\n", r, m.details[r])
	}

	fmt.Fprintln(w, "# TYPE matchdayheat_ingest_last_tick_timestamp_seconds gauge")
	var ts int64
	if !m.lastTick.IsZero() {
		ts = m.lastTick.Unix()
	}
	fmt.Fprintf(w, "matchdayheat_ingest_last_tick_timestamp_seconds %d\n", ts)
}
