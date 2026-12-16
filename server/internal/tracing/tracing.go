// Package tracing 接入 OpenTelemetry：HTTP 入口 span、上游 HTTP 客户端 span 和 W3C traceparent 传播。
// 未配置 DSH_EE_OTEL_ENDPOINT 时全局 tracer 是 no-op，不产生导出开销。
package tracing

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// tracerName 是库内 OTel instrumentation scope 的名字。
const tracerName = "github.com/hikariming/dsh-ee/server/internal/tracing"

func init() {
	// 即便未启用导出，也允许上游/测试设置的 provider 使用标准 W3C 传播。
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))
}

type Config struct {
	// Endpoint 是 OTLP/HTTP traces 端点；为空表示不启用导出。
	Endpoint string
	// ServiceName 写进 service.name；为空时用 dsh-ee。
	ServiceName string
	Version     string
	// SampleRatio 是根 span 的采样比例；0～1，默认 1。
	SampleRatio float64
}

// Setup 初始化 OTLP/HTTP trace 导出。返回的 shutdown 会 flush 队列，应在进程退出前调用。
func Setup(ctx context.Context, cfg Config) (func(context.Context) error, error) {
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		return func(context.Context) error { return nil }, nil
	}
	endpoint, err := normalizeEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	if cfg.SampleRatio < 0 || cfg.SampleRatio > 1 {
		return nil, fmt.Errorf("OTel 采样比例必须在 0 到 1 之间: %v", cfg.SampleRatio)
	}
	if cfg.ServiceName == "" {
		cfg.ServiceName = "dsh-ee"
	}
	exp, err := otlptracehttp.New(ctx,
		otlptracehttp.WithEndpointURL(endpoint),
		otlptracehttp.WithTimeout(5*time.Second),
	)
	if err != nil {
		return nil, err
	}
	attrs := []attribute.KeyValue{attribute.String("service.name", cfg.ServiceName)}
	if cfg.Version != "" {
		attrs = append(attrs, attribute.String("service.version", cfg.Version))
	}
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exp),
		sdktrace.WithResource(resource.NewSchemaless(attrs...)),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(cfg.SampleRatio))),
	)
	otel.SetTracerProvider(tp)
	return tp.Shutdown, nil
}

func normalizeEndpoint(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("DSH_EE_OTEL_ENDPOINT 不是合法 URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return "", fmt.Errorf("DSH_EE_OTEL_ENDPOINT 必须是 http(s)://host[:port]/path 形式: %q", raw)
	}
	// WithEndpointURL 不会自动补 /v1/traces；只给 base URL 时按标准 OTLP/HTTP 默认路径补齐。
	if u.Path == "" || u.Path == "/" {
		u.Path = "/v1/traces"
	}
	return u.String(), nil
}

// WrapClient 复制一个 *http.Client 并给 Transport 加上 span 与 traceparent 注入。
// 原 client 的 Timeout/CheckRedirect 等字段保留；nil 客户端保持 nil（由调用方创建默认客户端）。
func WrapClient(c *http.Client) *http.Client {
	if c == nil {
		return nil
	}
	if _, ok := c.Transport.(*transport); ok {
		return c
	}
	clone := *c
	clone.Transport = NewTransport(c.Transport)
	return &clone
}

// BaseTransport 返回 WrapClient/NewTransport 包装前的 transport；未包装时原样返回。
// 需要按具体传输层类型拷贝配置（连接测试、目录下载、npm 上游 IP 校验等）的代码先经过这里，
// 避免安全拨号策略因为包装层而失效。
func BaseTransport(rt http.RoundTripper) http.RoundTripper {
	if t, ok := rt.(*transport); ok {
		return t.base
	}
	return rt
}

// NewTransport 返回一个会为每次出站请求创建 client span、并把 W3C trace context 注入请求头的 Transport。
func NewTransport(base http.RoundTripper) http.RoundTripper {
	return &transport{base: base}
}

type transport struct {
	base http.RoundTripper
}

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, span := otel.Tracer(tracerName).Start(req.Context(), req.Method+" "+req.URL.Host,
		trace.WithSpanKind(trace.SpanKindClient))
	defer span.End()
	span.SetAttributes(
		attribute.String("http.request.method", req.Method),
		attribute.String("server.address", req.URL.Host),
	)
	if req.URL.Path != "" {
		span.SetAttributes(attribute.String("url.path", req.URL.Path))
	}
	clone := req.Clone(ctx)
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(clone.Header))
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(clone)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}
	span.SetAttributes(attribute.Int("http.response.status_code", resp.StatusCode))
	if resp.StatusCode >= 500 {
		span.SetStatus(codes.Error, resp.Status)
	}
	return resp, nil
}
