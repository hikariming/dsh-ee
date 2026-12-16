package tracing

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func installTestTracer(t *testing.T) *tracetest.InMemoryExporter {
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

func TestNormalizeEndpoint(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"http://collector:4318", "http://collector:4318/v1/traces"},
		{"http://collector:4318/", "http://collector:4318/v1/traces"},
		{"http://collector:4318/v1/traces", "http://collector:4318/v1/traces"},
		{"https://collector/otlp/v1/traces", "https://collector/otlp/v1/traces"},
	} {
		got, err := normalizeEndpoint(c.in)
		if err != nil || got != c.want {
			t.Fatalf("normalizeEndpoint(%q) = %q, %v；期望 %q", c.in, got, err, c.want)
		}
	}
	for _, in := range []string{"collector:4318", "ftp://collector/v1/traces", "http:///v1/traces"} {
		if _, err := normalizeEndpoint(in); err == nil {
			t.Fatalf("normalizeEndpoint(%q) 应报错", in)
		}
	}
}

// 出站请求带 W3C traceparent，并产生一条 client span。
func TestTransportPropagatesTraceContext(t *testing.T) {
	exp := installTestTracer(t)
	var gotTraceparent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTraceparent = r.Header.Get("traceparent")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	ctx, parent := otel.Tracer("test").Start(context.Background(), "parent")
	defer parent.End()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/chat/completions", nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: NewTransport(nil)}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if gotTraceparent == "" || !strings.Contains(gotTraceparent, parent.SpanContext().TraceID().String()) {
		t.Fatalf("上游没有收到当前 trace 的 traceparent：%q（trace=%s）", gotTraceparent, parent.SpanContext().TraceID())
	}
	var found bool
	for _, s := range exp.GetSpans() {
		if s.SpanKind != trace.SpanKindClient {
			continue
		}
		found = true
		if !hasAttr(s.Attributes, "http.request.method", http.MethodPost) ||
			!hasAttr(s.Attributes, "http.response.status_code", int64(http.StatusNoContent)) {
			t.Fatalf("client span 属性不对：%+v", s.Attributes)
		}
	}
	if !found {
		t.Fatal("没有产生 client span")
	}
}

func hasAttr(attrs []attribute.KeyValue, key string, want any) bool {
	for _, a := range attrs {
		if string(a.Key) == key {
			switch v := want.(type) {
			case string:
				return a.Value.AsString() == v
			case int64:
				return a.Value.AsInt64() == v
			}
		}
	}
	return false
}

// Setup 能把 span flush 到 OTLP/HTTP 端点；只给 base URL 时走 /v1/traces。
func TestSetupExportsToOTLP(t *testing.T) {
	prev := otel.GetTracerProvider()
	defer otel.SetTracerProvider(prev)
	got := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
		select {
		case got <- r.URL.Path:
		default:
		}
	}))
	defer srv.Close()

	shutdown, err := Setup(context.Background(), Config{
		Endpoint:    srv.URL,
		ServiceName: "dsh-ee-test",
		Version:     "v1.2.3",
		SampleRatio: 1,
	})
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	_, span := otel.Tracer("test").Start(context.Background(), "exported")
	span.End()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := shutdown(ctx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	select {
	case path := <-got:
		if path != "/v1/traces" {
			t.Fatalf("OTLP 路径应为 /v1/traces，实际 %q", path)
		}
	case <-ctx.Done():
		t.Fatal("等待 OTLP 导出超时")
	}
}
