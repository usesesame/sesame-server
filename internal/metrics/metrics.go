package metrics

import (
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type requestKey struct {
	route  string
	status string
}

type requestStat struct {
	count   uint64
	seconds float64
}

type pool struct {
	name  string
	stats func() sql.DBStats
}

type counter struct {
	name  string
	help  string
	value func() uint64
}

type gauge struct {
	name  string
	help  string
	value func() (int64, bool)
}

type Registry struct {
	mutex    sync.Mutex
	requests map[requestKey]*requestStat
	pools    []pool
	counters []counter
	gauges   []gauge
}

func New() *Registry {
	return &Registry{requests: map[requestKey]*requestStat{}}
}

func (r *Registry) ObserveRequest(route string, status int, elapsed time.Duration) {
	r.observe(route, statusClass(status), elapsed)
}

func (r *Registry) ObserveBusyRefusal(route string, elapsed time.Duration) {
	r.observe(route, "busy", elapsed)
}

func (r *Registry) observe(route, class string, elapsed time.Duration) {
	key := requestKey{route: route, status: class}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	stat := r.requests[key]
	if stat == nil {
		stat = &requestStat{}
		r.requests[key] = stat
	}
	stat.count++
	stat.seconds += elapsed.Seconds()
}

func (r *Registry) AddPool(name string, stats func() sql.DBStats) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.pools = append(r.pools, pool{name: name, stats: stats})
}

func (r *Registry) AddCounter(name, help string, value func() uint64) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.counters = append(r.counters, counter{name: name, help: help, value: value})
}

func (r *Registry) AddGauge(name, help string, value func() (int64, bool)) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.gauges = append(r.gauges, gauge{name: name, help: help, value: value})
}

func statusClass(status int) string {
	if status < 100 || status > 599 {
		return "other"
	}
	return strconv.Itoa(status/100) + "xx"
}

func (r *Registry) WriteTo(w io.Writer) (int64, error) {
	r.mutex.Lock()
	keys := make([]requestKey, 0, len(r.requests))
	stats := make(map[requestKey]requestStat, len(r.requests))
	for key, stat := range r.requests {
		keys = append(keys, key)
		stats[key] = *stat
	}
	pools := append([]pool(nil), r.pools...)
	counters := append([]counter(nil), r.counters...)
	gauges := append([]gauge(nil), r.gauges...)
	r.mutex.Unlock()
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].route != keys[j].route {
			return keys[i].route < keys[j].route
		}
		return keys[i].status < keys[j].status
	})

	var out strings.Builder
	out.WriteString("# HELP sesame_http_requests_total Requests answered, by route pattern and status class.\n# TYPE sesame_http_requests_total counter\n")
	for _, key := range keys {
		fmt.Fprintf(&out, "sesame_http_requests_total{route=%s,status=%s} %d\n", label(key.route), label(key.status), stats[key].count)
	}
	out.WriteString("# HELP sesame_http_request_seconds_total Time spent answering requests, by route pattern and status class.\n# TYPE sesame_http_request_seconds_total counter\n")
	for _, key := range keys {
		fmt.Fprintf(&out, "sesame_http_request_seconds_total{route=%s,status=%s} %s\n", label(key.route), label(key.status), number(stats[key].seconds))
	}
	poolLines := []struct {
		name, help, kind string
		value            func(sql.DBStats) string
	}{
		{"sesame_db_open_connections", "Open database connections.", "gauge", func(s sql.DBStats) string { return strconv.Itoa(s.OpenConnections) }},
		{"sesame_db_in_use_connections", "Database connections in use.", "gauge", func(s sql.DBStats) string { return strconv.Itoa(s.InUse) }},
		{"sesame_db_max_open_connections", "The pool's connection limit.", "gauge", func(s sql.DBStats) string { return strconv.Itoa(s.MaxOpenConnections) }},
		{"sesame_db_waits_total", "Times a request waited for a free database connection.", "counter", func(s sql.DBStats) string { return strconv.FormatInt(s.WaitCount, 10) }},
		{"sesame_db_wait_seconds_total", "Time spent waiting for a free database connection.", "counter", func(s sql.DBStats) string { return number(s.WaitDuration.Seconds()) }},
	}
	for _, line := range poolLines {
		fmt.Fprintf(&out, "# HELP %s %s\n# TYPE %s %s\n", line.name, line.help, line.name, line.kind)
		for _, p := range pools {
			fmt.Fprintf(&out, "%s{pool=%s} %s\n", line.name, label(p.name), line.value(p.stats()))
		}
	}
	for _, c := range counters {
		fmt.Fprintf(&out, "# HELP %s %s\n# TYPE %s counter\n%s %d\n", c.name, c.help, c.name, c.name, c.value())
	}
	for _, g := range gauges {
		value, known := g.value()
		if !known {
			continue
		}
		fmt.Fprintf(&out, "# HELP %s %s\n# TYPE %s gauge\n%s %d\n", g.name, g.help, g.name, g.name, value)
	}
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	fmt.Fprintf(&out, "# HELP sesame_go_goroutines Goroutines running.\n# TYPE sesame_go_goroutines gauge\nsesame_go_goroutines %d\n", runtime.NumGoroutine())
	fmt.Fprintf(&out, "# HELP sesame_go_heap_bytes Bytes of allocated heap objects.\n# TYPE sesame_go_heap_bytes gauge\nsesame_go_heap_bytes %d\n", memory.HeapAlloc)
	fmt.Fprintf(&out, "# HELP sesame_go_memory_bytes Bytes of memory the Go runtime holds from the system.\n# TYPE sesame_go_memory_bytes gauge\nsesame_go_memory_bytes %d\n", memory.Sys)
	written, err := io.WriteString(w, out.String())
	return int64(written), err
}

func (r *Registry) Handler() http.Handler {
	return http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/metrics" {
			http.NotFound(response, request)
			return
		}
		if request.Method != http.MethodGet && request.Method != http.MethodHead {
			response.Header().Set("Allow", "GET, HEAD")
			http.Error(response, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		response.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		response.Header().Set("Cache-Control", "no-store")
		if request.Method == http.MethodHead {
			return
		}
		_, _ = r.WriteTo(response)
	})
}

func label(value string) string {
	return strconv.Quote(strings.ToValidUTF8(value, "?"))
}

func number(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}
