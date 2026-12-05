package httpapi

import (
	"net/http"
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// recordSpans installs a tracer provider that keeps finished spans in
// memory until the test ends.
func recordSpans(t *testing.T) *tracetest.InMemoryExporter {
	t.Helper()
	exporter := tracetest.NewInMemoryExporter()
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter)))
	t.Cleanup(func() { otel.SetTracerProvider(previous) })
	return exporter
}

func TestSyncRequestsAreTracedWithoutHealthChecks(t *testing.T) {
	exporter := recordSpans(t)
	srv := newPushServer(t, &fakeStore{})

	resp := postPush(t, srv, "application/json", pushBody(mutationJSON("01a23e59-c400-7000-8000-000000000101", testNow)))
	_ = resp.Body.Close()
	health := doRequest(t, srv, http.MethodGet, "/healthz")
	_ = health.Body.Close()

	spans := exporter.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("got %d spans, want only the push: %v", len(spans), spans.Snapshots())
	}
	span := spans[0]
	if span.Name != "POST /v2/sync/push" {
		t.Errorf("span name = %q", span.Name)
	}
	attrs := map[string]string{}
	for _, kv := range span.Attributes {
		attrs[string(kv.Key)] = kv.Value.String()
	}
	if attrs["fieldsync.device.id"] != testDevice || attrs["fieldsync.clinic.id"] != testClinic {
		t.Errorf("span attributes = %v", attrs)
	}
	for key := range attrs {
		if key == "fieldsync.fields" || key == "http.request.body" {
			t.Errorf("the span carries request content: %s", key)
		}
	}
}
