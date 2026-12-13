package observability

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestTracer_HTTPMiddleware(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	tracer := newTracerWithProvider(tp, "url-shortener-test")

	r := chi.NewRouter()
	r.Use(tracer.HTTPMiddleware)
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	r.Get("/{code}", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusFound)
	})
	r.Get("/boom", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})

	// /healthz should be skipped.
	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recHealth := httptest.NewRecorder()
	r.ServeHTTP(recHealth, reqHealth)
	if got := recHealth.Header().Get("X-Trace-ID"); got != "" {
		t.Fatalf("expected /healthz to skip tracing, got X-Trace-ID=%q", got)
	}
	if len(exporter.GetSpans()) != 0 {
		t.Fatalf("expected 0 spans for /healthz, got %d", len(exporter.GetSpans()))
	}

	// /{code} should emit a low-cardinality span name and X-Trace-ID header.
	reqRedirect := httptest.NewRequest(http.MethodGet, "/abc123", nil)
	recRedirect := httptest.NewRecorder()
	r.ServeHTTP(recRedirect, reqRedirect)
	if recRedirect.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d", recRedirect.Code)
	}
	traceID := recRedirect.Header().Get("X-Trace-ID")
	if len(traceID) != 32 {
		t.Fatalf("expected 32-char X-Trace-ID header, got %q", traceID)
	}

	spans := exporter.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("expected 1 span, got %d", len(spans))
	}
	if spans[0].Name != "GET /{code}" {
		t.Fatalf("expected span name 'GET /{code}', got %q", spans[0].Name)
	}
	if spans[0].SpanContext.TraceID().String() != traceID {
		t.Fatalf("expected span trace ID %q, got %q", traceID, spans[0].SpanContext.TraceID().String())
	}

	// 5xx response should mark span status as Error.
	reqErr := httptest.NewRequest(http.MethodGet, "/boom", nil)
	recErr := httptest.NewRecorder()
	r.ServeHTTP(recErr, reqErr)
	spans = exporter.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("expected 2 spans, got %d", len(spans))
	}
	if spans[1].Status.Code != codes.Error {
		t.Fatalf("expected Error span status on 500, got %v", spans[1].Status.Code)
	}
}
