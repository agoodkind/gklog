package trace_test

import (
	"context"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	oteltrace "go.opentelemetry.io/otel/trace"
	"goodkind.io/gklog/trace"
)

func TestSetupInstallsSamplerAndWrappedProvider(t *testing.T) {
	previous := otel.GetTracerProvider()
	t.Cleanup(func() { otel.SetTracerProvider(previous) })
	var original oteltrace.TracerProvider
	var wrapped *providerWrapper
	closer, err := trace.Setup(trace.Options{
		Sampler: sdktrace.NeverSample(),
		WrapTracerProvider: func(provider oteltrace.TracerProvider) oteltrace.TracerProvider {
			original = provider
			wrapped = &providerWrapper{TracerProvider: provider}

			return wrapped
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := closer.Close(); err != nil {
			t.Error(err)
		}
	})
	if otel.GetTracerProvider() != wrapped {
		t.Fatal("Setup did not install the wrapped provider")
	}

	_, span := trace.StartSpan(context.Background(), "unsampled root")
	if span.IsRecording() || span.SpanContext().IsSampled() || !span.SpanContext().IsValid() {
		t.Fatalf(
			"custom sampler span context = %v, recording = %v",
			span.SpanContext(),
			span.IsRecording(),
		)
	}

	span.End()
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}

	if original == nil {
		t.Fatal("wrapper did not receive the SDK provider")
	}
}

func TestSetupCloserShutsDownOriginalSDKProvider(t *testing.T) {
	previous := otel.GetTracerProvider()
	t.Cleanup(func() { otel.SetTracerProvider(previous) })
	var original oteltrace.TracerProvider
	closer, err := trace.Setup(trace.Options{
		WrapTracerProvider: func(provider oteltrace.TracerProvider) oteltrace.TracerProvider {
			original = provider

			return &providerWrapper{TracerProvider: provider}
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := closer.Close(); err != nil {
			t.Error(err)
		}
	})
	tracer := original.Tracer("shutdown-test")
	_, before := tracer.Start(context.Background(), "before close")
	if !before.IsRecording() {
		t.Fatal("default sampler did not record before close")
	}

	before.End()
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}

	_, after := original.Tracer("after-shutdown-test").Start(context.Background(), "after close")
	if after.IsRecording() {
		t.Fatal("returned closer did not shut down the SDK provider")
	}

	after.End()
}

func TestSetupRejectsNilWrapperAndShutsDownSDKProvider(t *testing.T) {
	previous := otel.GetTracerProvider()
	var original oteltrace.TracerProvider
	closer, err := trace.Setup(trace.Options{
		WrapTracerProvider: func(provider oteltrace.TracerProvider) oteltrace.TracerProvider {
			original = provider

			return nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "nil tracer provider") || closer != nil {
		t.Fatalf("nil wrapper result = %v, %v", closer, err)
	}

	if otel.GetTracerProvider() != previous {
		t.Fatal("failed Setup replaced the global provider")
	}

	if original == nil {
		t.Fatal("wrapper did not receive the SDK provider")
	}

	_, span := original.Tracer("failed-setup-test").Start(
		context.Background(),
		"after failed setup",
	)
	if span.IsRecording() {
		t.Fatal("failed Setup did not shut down the SDK provider")
	}

	span.End()
}

func TestSetupMergesServiceAttributesWithDefaultResource(t *testing.T) {
	previous := otel.GetTracerProvider()
	t.Cleanup(func() { otel.SetTracerProvider(previous) })

	closer, err := trace.Setup(trace.Options{
		ServiceName:      "billing-api",
		ServiceNamespace: "payments",
	})
	if err != nil {
		t.Fatalf("Setup returned unexpected error: %v", err)
	}

	t.Cleanup(func() {
		if closeErr := closer.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})

	_, span := trace.StartSpan(context.Background(), "resource-check")
	defer span.End()

	readOnlySpan, ok := span.(sdktrace.ReadOnlySpan)
	if !ok {
		t.Fatalf("span type = %T, want sdktrace.ReadOnlySpan", span)
	}

	gotResource := readOnlySpan.Resource()
	defaultResource := resource.Default()
	if gotResource.SchemaURL() != defaultResource.SchemaURL() {
		t.Fatalf(
			"resource SchemaURL = %q, want %q",
			gotResource.SchemaURL(),
			defaultResource.SchemaURL(),
		)
	}

	attributes := gotResource.Set()
	serviceName, ok := attributes.Value(attribute.Key("service.name"))
	if !ok || serviceName.AsString() != "billing-api" {
		t.Fatalf("service.name = %v (present=%v), want %q", serviceName, ok, "billing-api")
	}

	serviceNamespace, ok := attributes.Value(attribute.Key("service.namespace"))
	if !ok || serviceNamespace.AsString() != "payments" {
		t.Fatalf("service.namespace = %v (present=%v), want %q", serviceNamespace, ok, "payments")
	}

	if _, hasSDKName := attributes.Value(attribute.Key("telemetry.sdk.name")); !hasSDKName {
		t.Fatal("merged resource omitted default telemetry.sdk.name attribute")
	}
}

type providerWrapper struct {
	oteltrace.TracerProvider
}
