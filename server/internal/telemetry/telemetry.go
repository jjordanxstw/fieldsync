// Package telemetry sets up OpenTelemetry tracing for the server
// (docs/adr/0013-opentelemetry-tracing-off-by-default.md). Tracing is off
// unless enabled; then spans are exported over OTLP/HTTP to the collector
// named by the standard OTEL_EXPORTER_OTLP_* environment variables.
package telemetry

import (
	"context"
	"errors"
	"fmt"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
)

// ServiceName is the service name traces are reported under.
const ServiceName = "fieldsync-server"

// Shutdown flushes buffered spans and stops the exporter.
type Shutdown func(context.Context) error

// Setup installs a global tracer provider that exports spans over
// OTLP/HTTP, and the W3C trace-context propagator. When enabled is false it
// changes nothing, so every tracer stays a no-op and costs next to nothing.
func Setup(ctx context.Context, enabled bool, version string) (Shutdown, error) {
	if !enabled {
		return func(context.Context) error { return nil }, nil
	}
	exporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("create the OTLP trace exporter: %w", err)
	}
	return install(exporter, version)
}

// install sets up the global provider with any span exporter; tests pass an
// in-memory one.
func install(exporter sdktrace.SpanExporter, version string) (Shutdown, error) {
	res, err := resource.Merge(resource.Default(), resource.NewSchemaless(
		semconv.ServiceName(ServiceName),
		semconv.ServiceVersion(version),
		attribute.String("service.namespace", "fieldsync"),
	))
	if err != nil && !errors.Is(err, resource.ErrPartialResource) && !errors.Is(err, resource.ErrSchemaURLConflict) {
		return nil, fmt.Errorf("describe the service: %w", err)
	}
	// The sampler comes from OTEL_TRACES_SAMPLER (default: sample every
	// trace that its parent sampled, and every new trace).
	provider := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exporter), sdktrace.WithResource(res))
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	return provider.Shutdown, nil
}
