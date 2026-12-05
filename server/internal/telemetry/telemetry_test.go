package telemetry

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// restoreGlobals puts the global tracer provider back after a test.
func restoreGlobals(t *testing.T) {
	t.Helper()
	provider, propagator := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	t.Cleanup(func() {
		// Setting a global to its current value only logs a warning.
		if otel.GetTracerProvider() != provider {
			otel.SetTracerProvider(provider)
		}
		if otel.GetTextMapPropagator() != propagator {
			otel.SetTextMapPropagator(propagator)
		}
	})
}

func TestSetupDisabledChangesNothing(t *testing.T) {
	restoreGlobals(t)
	before := otel.GetTracerProvider()
	shutdown, err := Setup(t.Context(), false, "test")
	if err != nil {
		t.Fatal(err)
	}
	if otel.GetTracerProvider() != before {
		t.Error("disabled tracing replaced the tracer provider")
	}
	if err := shutdown(t.Context()); err != nil {
		t.Errorf("shutdown: %v", err)
	}
}

func TestSetupEnabledInstallsAnExportingProvider(t *testing.T) {
	restoreGlobals(t)
	// The exporter connects lazily, so an unreachable endpoint is fine
	// while no span is exported.
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:1")
	shutdown, err := Setup(t.Context(), true, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := otel.GetTracerProvider().(*sdktrace.TracerProvider); !ok {
		t.Errorf("tracer provider is %T, want the SDK provider", otel.GetTracerProvider())
	}
	if err := shutdown(t.Context()); err != nil {
		t.Errorf("shutdown: %v", err)
	}
}

func TestSpansDescribeTheService(t *testing.T) {
	restoreGlobals(t)
	exporter := tracetest.NewInMemoryExporter()
	shutdown, err := install(exporter, "1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	_, span := otel.Tracer("test").Start(context.Background(), "work")
	span.End()
	// The in-memory exporter forgets its spans on shutdown, so flush first.
	provider, _ := otel.GetTracerProvider().(*sdktrace.TracerProvider)
	if err := provider.ForceFlush(t.Context()); err != nil {
		t.Fatal(err)
	}
	spans := exporter.GetSpans()
	defer func() { _ = shutdown(t.Context()) }()
	if len(spans) != 1 || spans[0].Name != "work" {
		t.Fatalf("spans = %v", spans)
	}
	attrs := map[string]string{}
	for _, kv := range spans[0].Resource.Attributes() {
		attrs[string(kv.Key)] = kv.Value.String()
	}
	if attrs["service.name"] != ServiceName || attrs["service.version"] != "1.2.3" {
		t.Errorf("resource attributes = %v", attrs)
	}
}
