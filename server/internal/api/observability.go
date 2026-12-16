package api

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// durationBuckets 是请求与上游调用耗时的直方图边界（秒）。桶数少，便于控制 /metrics 体积。
var durationBuckets = []float64{0.01, 0.05, 0.25, 1, 5, 30, 120}

type durationStats struct {
	count   uint64
	sum     float64
	buckets [7]uint64
}

func (d *durationStats) observe(elapsed time.Duration) {
	d.count++
	seconds := elapsed.Seconds()
	d.sum += seconds
	for i, bucket := range durationBuckets {
		if seconds <= bucket {
			d.buckets[i]++
		}
	}
}

type promLabel struct {
	name  string
	value string
}

func promLabelValue(v string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(v)
}

func writePromLabels(b *strings.Builder, labels []promLabel, extra ...promLabel) {
	b.WriteByte('{')
	for i, label := range labels {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(label.name)
		b.WriteString(`="`)
		b.WriteString(promLabelValue(label.value))
		b.WriteByte('"')
	}
	for _, label := range extra {
		b.WriteByte(',')
		b.WriteString(label.name)
		b.WriteString(`="`)
		b.WriteString(promLabelValue(label.value))
		b.WriteByte('"')
	}
	b.WriteByte('}')
}

func writeHistogram(b *strings.Builder, name string, labels []promLabel, d *durationStats) {
	for i, bucket := range durationBuckets {
		fmt.Fprintf(b, "%s_bucket", name)
		writePromLabels(b, labels, promLabel{name: "le", value: strconv.FormatFloat(bucket, 'g', -1, 64)})
		fmt.Fprintf(b, " %d\n", d.buckets[i])
	}
	fmt.Fprintf(b, "%s_bucket", name)
	writePromLabels(b, labels, promLabel{name: "le", value: "+Inf"})
	fmt.Fprintf(b, " %d\n", d.count)
	fmt.Fprintf(b, "%s_sum", name)
	writePromLabels(b, labels)
	fmt.Fprintf(b, " %g\n", d.sum)
	fmt.Fprintf(b, "%s_count", name)
	writePromLabels(b, labels)
	fmt.Fprintf(b, " %d\n", d.count)
}

type httpCounterKey struct {
	method string
	route  string
	status int
}

type httpDurationKey struct {
	method string
	route  string
}

// httpMetrics 只记录已注册路由的模板路径（如 /api/admin/users/{id}），不记录真实路径参数。
type httpMetrics struct {
	mu        sync.Mutex
	requests  map[httpCounterKey]uint64
	durations map[httpDurationKey]*durationStats
}

func (m *httpMetrics) observe(method, route string, status int, elapsed time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.requests == nil {
		m.requests = map[httpCounterKey]uint64{}
	}
	if m.durations == nil {
		m.durations = map[httpDurationKey]*durationStats{}
	}
	m.requests[httpCounterKey{method: method, route: route, status: status}]++
	key := httpDurationKey{method: method, route: route}
	stats := m.durations[key]
	if stats == nil {
		stats = &durationStats{}
		m.durations[key] = stats
	}
	stats.observe(elapsed)
}

func (m *httpMetrics) writePrometheus(b *strings.Builder) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b.WriteString("# HELP dsh_ee_http_requests_total 按路由、方法和状态码统计的 HTTP 请求数\n")
	b.WriteString("# TYPE dsh_ee_http_requests_total counter\n")
	reqKeys := make([]httpCounterKey, 0, len(m.requests))
	for key := range m.requests {
		reqKeys = append(reqKeys, key)
	}
	sort.Slice(reqKeys, func(i, j int) bool {
		if reqKeys[i].route != reqKeys[j].route {
			return reqKeys[i].route < reqKeys[j].route
		}
		if reqKeys[i].method != reqKeys[j].method {
			return reqKeys[i].method < reqKeys[j].method
		}
		return reqKeys[i].status < reqKeys[j].status
	})
	for _, key := range reqKeys {
		b.WriteString("dsh_ee_http_requests_total")
		writePromLabels(b, []promLabel{
			{name: "method", value: key.method},
			{name: "route", value: key.route},
			{name: "status", value: strconv.Itoa(key.status)},
		})
		fmt.Fprintf(b, " %d\n", m.requests[key])
	}
	b.WriteString("# HELP dsh_ee_http_request_duration_seconds HTTP 请求耗时（秒）\n")
	b.WriteString("# TYPE dsh_ee_http_request_duration_seconds histogram\n")
	durationKeys := make([]httpDurationKey, 0, len(m.durations))
	for key := range m.durations {
		durationKeys = append(durationKeys, key)
	}
	sort.Slice(durationKeys, func(i, j int) bool {
		if durationKeys[i].route != durationKeys[j].route {
			return durationKeys[i].route < durationKeys[j].route
		}
		return durationKeys[i].method < durationKeys[j].method
	})
	for _, key := range durationKeys {
		writeHistogram(b, "dsh_ee_http_request_duration_seconds", []promLabel{
			{name: "method", value: key.method},
			{name: "route", value: key.route},
		}, m.durations[key])
	}
}

type llmCounterKey struct {
	provider string
	model    string
	status   int
}

type llmDurationKey struct {
	provider string
	model    string
}

// llmMetrics 记录记账成功的模型调用。provider/model 来自管理员配置，是有限的可枚举集合。
type llmMetrics struct {
	mu        sync.Mutex
	requests  map[llmCounterKey]uint64
	durations map[llmDurationKey]*durationStats
}

func (m *llmMetrics) observe(provider, model string, status int, elapsed time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.requests == nil {
		m.requests = map[llmCounterKey]uint64{}
	}
	if m.durations == nil {
		m.durations = map[llmDurationKey]*durationStats{}
	}
	m.requests[llmCounterKey{provider: provider, model: model, status: status}]++
	key := llmDurationKey{provider: provider, model: model}
	stats := m.durations[key]
	if stats == nil {
		stats = &durationStats{}
		m.durations[key] = stats
	}
	stats.observe(elapsed)
}

func (m *llmMetrics) writePrometheus(b *strings.Builder) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b.WriteString("# HELP dsh_ee_llm_requests_total 记账成功的模型调用数（按上游、模型和状态码）\n")
	b.WriteString("# TYPE dsh_ee_llm_requests_total counter\n")
	reqKeys := make([]llmCounterKey, 0, len(m.requests))
	for key := range m.requests {
		reqKeys = append(reqKeys, key)
	}
	sort.Slice(reqKeys, func(i, j int) bool {
		if reqKeys[i].provider != reqKeys[j].provider {
			return reqKeys[i].provider < reqKeys[j].provider
		}
		if reqKeys[i].model != reqKeys[j].model {
			return reqKeys[i].model < reqKeys[j].model
		}
		return reqKeys[i].status < reqKeys[j].status
	})
	for _, key := range reqKeys {
		b.WriteString("dsh_ee_llm_requests_total")
		writePromLabels(b, []promLabel{
			{name: "provider", value: key.provider},
			{name: "model", value: key.model},
			{name: "status", value: strconv.Itoa(key.status)},
		})
		fmt.Fprintf(b, " %d\n", m.requests[key])
	}
	b.WriteString("# HELP dsh_ee_llm_request_duration_seconds 模型调用耗时（秒，含流式响应读完）\n")
	b.WriteString("# TYPE dsh_ee_llm_request_duration_seconds histogram\n")
	durationKeys := make([]llmDurationKey, 0, len(m.durations))
	for key := range m.durations {
		durationKeys = append(durationKeys, key)
	}
	sort.Slice(durationKeys, func(i, j int) bool {
		if durationKeys[i].provider != durationKeys[j].provider {
			return durationKeys[i].provider < durationKeys[j].provider
		}
		return durationKeys[i].model < durationKeys[j].model
	})
	for _, key := range durationKeys {
		writeHistogram(b, "dsh_ee_llm_request_duration_seconds", []promLabel{
			{name: "provider", value: key.provider},
			{name: "model", value: key.model},
		}, m.durations[key])
	}
}

// metricRoute 去掉注册 pattern 里的方法前缀；HTTP 指标只用路由模板，不用带 ID 的真实路径。
func metricRoute(pattern string) string {
	if i := strings.IndexByte(pattern, ' '); i >= 0 && i < len(pattern)-1 {
		return pattern[i+1:]
	}
	return pattern
}

func (s *Server) observeRoute(pattern string, next http.Handler) http.Handler {
	route := metricRoute(pattern)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		s.httpMetrics.observe(r.Method, route, rec.status, time.Since(start))
	})
}
