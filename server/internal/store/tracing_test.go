package store_test

import (
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/jjordanxstw/fieldsync/server/internal/store/storetest"
)

func TestStoreSpansCountOutcomesAndLockWaits(t *testing.T) {
	s := storetest.New(t)
	exporter := tracetest.NewInMemoryExporter()
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter)))
	t.Cleanup(func() { otel.SetTracerProvider(previous) })

	var b builder
	m := createPatient(t, &b, hlcAt(baseWall, 0, deviceA))
	push(t, s, deviceA, m, m)
	if _, err := s.Pull(t.Context(), storetest.Clinic, 0, 10); err != nil {
		t.Fatal(err)
	}

	byName := map[string]sdktrace.ReadOnlySpan{}
	for _, span := range exporter.GetSpans().Snapshots() {
		byName[span.Name()] = span
	}
	attrs := func(name string) map[string]string {
		out := map[string]string{}
		for _, kv := range byName[name].Attributes() {
			out[string(kv.Key)] = kv.Value.String()
		}
		return out
	}
	pushSpan, lockSpan := byName["store.Push"], byName["store.lock_change_log"]
	if pushSpan == nil || lockSpan == nil || byName["store.Pull"] == nil {
		t.Fatalf("spans = %v", byName)
	}
	if lockSpan.Parent().SpanID() != pushSpan.SpanContext().SpanID() {
		t.Error("the lock wait is not a child of the push")
	}
	if got := attrs("store.Push"); got["fieldsync.mutations"] != "2" || got["fieldsync.mutations.applied"] != "1" ||
		got["fieldsync.mutations.duplicate"] != "1" || got["fieldsync.clinic.id"] != storetest.Clinic {
		t.Errorf("push span attributes = %v", got)
	}
	if got := attrs("store.Pull"); got["fieldsync.changes"] != "1" || got["fieldsync.has_more"] != "false" {
		t.Errorf("pull span attributes = %v", got)
	}
}
