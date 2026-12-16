package api

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/hikariming/dsh-ee/server/internal/tracing"
)

func installAPITestTracer(t *testing.T) *tracetest.InMemoryExporter {
	t.Helper()
	prev := otel.GetTracerProvider()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		_ = tp.Shutdown(context.Background())
		otel.SetTracerProvider(prev)
	})
	return exp
}

// 入口 span 继承上游 traceparent，带 request_id / 路径 / 状态，并把 trace_id 写进访问日志。
func TestRequestSpanAndTraceLog(t *testing.T) {
	exp := installAPITestTracer(t)
	var buf bytes.Buffer
	s := &Server{log: slog.New(slog.NewTextHandler(&buf, nil))}
	h := s.requestID(s.traceRequests(s.logRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))))

	ctx, parent := otel.Tracer("test").Start(context.Background(), "incoming")
	defer parent.End()
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))
	req.Header.Set("X-Request-Id", "trace-test")
	h.ServeHTTP(httptest.NewRecorder(), req)

	traceID := parent.SpanContext().TraceID().String()
	if !strings.Contains(buf.String(), "trace_id="+traceID) {
		t.Fatalf("访问日志应带 trace_id=%s：%s", traceID, buf.String())
	}
	var found bool
	for _, sp := range exp.GetSpans() {
		if sp.SpanKind != trace.SpanKindServer {
			continue
		}
		found = true
		if sp.SpanContext.TraceID().String() != traceID ||
			sp.Parent.SpanID() != parent.SpanContext().SpanID() ||
			!spanAttr(sp.Attributes, "http.request.method", http.MethodGet) ||
			!spanAttr(sp.Attributes, "url.path", "/v1/models") ||
			!spanAttr(sp.Attributes, "dsh_ee.request_id", "trace-test") ||
			!spanAttrInt(sp.Attributes, "http.response.status_code", http.StatusCreated) {
			t.Fatalf("server span 不对：trace=%s parent=%v attrs=%+v", sp.SpanContext.TraceID(), sp.Parent, sp.Attributes)
		}
	}
	if !found {
		t.Fatal("没有产生 server span")
	}
}

func spanAttr(attrs []attribute.KeyValue, key, want string) bool {
	for _, a := range attrs {
		if string(a.Key) == key {
			return a.Value.AsString() == want
		}
	}
	return false
}

func spanAttrInt(attrs []attribute.KeyValue, key string, want int) bool {
	for _, a := range attrs {
		if string(a.Key) == key {
			return int(a.Value.AsInt64()) == want
		}
	}
	return false
}

// 超过阈值记 WARN，未超过仍记 INFO。
func TestSlowRequestLogLevel(t *testing.T) {
	var buf bytes.Buffer
	s := &Server{
		log:  slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})),
		opts: Options{SlowRequestThreshold: 400 * time.Millisecond},
	}
	slow := s.requestID(s.traceRequests(s.logRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(500 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))))
	fast := s.requestID(s.traceRequests(s.logRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))))
	slowReq := httptest.NewRequest(http.MethodGet, "/api/admin/overview", nil)
	slowReq.Header.Set("X-Request-Id", "slow-test")
	slow.ServeHTTP(httptest.NewRecorder(), slowReq)
	fastReq := httptest.NewRequest(http.MethodGet, "/api/admin/overview", nil)
	fastReq.Header.Set("X-Request-Id", "fast-test")
	fast.ServeHTTP(httptest.NewRecorder(), fastReq)

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("应有两行访问日志，实际 %d：%q", len(lines), buf.String())
	}
	if !strings.Contains(lines[0], "level=WARN") || !strings.Contains(lines[0], "request_id=slow-test") {
		t.Fatalf("慢请求应记 WARN：%q", lines[0])
	}
	if !strings.Contains(lines[1], "level=INFO") || !strings.Contains(lines[1], "request_id=fast-test") {
		t.Fatalf("快请求应保留 INFO：%q", lines[1])
	}
}

func TestNewWrapsTracingClients(t *testing.T) {
	baseUpstream := &http.Client{Transport: &http.Transport{}}
	baseOIDC := &http.Client{Transport: &http.Transport{}}
	s := New(nil, nil, Options{
		DataDir:    t.TempDir(),
		Upstream:   baseUpstream,
		OIDCClient: baseOIDC,
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if s.upstream == baseUpstream || tracing.BaseTransport(s.upstream.Transport) != baseUpstream.Transport {
		t.Fatal("模型上游客户端应被包一层并保留原始 transport")
	}
	if s.opts.OIDCClient == baseOIDC || tracing.BaseTransport(s.opts.OIDCClient.Transport) != baseOIDC.Transport {
		t.Fatal("OIDC 客户端应被包一层并保留原始 transport")
	}
}

// 连接试连仍要能看穿 tracing 包装拿到原始 transport，否则生产默认的拨号级 IP 校验会不见了。
func TestConnTestHTTPUnwrapsTracingTransport(t *testing.T) {
	s := &Server{upstream: &http.Client{Transport: tracing.NewTransport(nil)}}
	hc := s.connTestHTTP(&assetSpec{URL: "https://example.com"})
	tr, ok := hc.Transport.(*http.Transport)
	if !ok || tr.DialContext == nil {
		t.Fatal("tracing 包装下无法识别默认 transport，连接测试应装上拨号级 IP 校验")
	}
}
