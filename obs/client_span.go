package obs

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// StartClientSpan starts a client span named name, a child of the span ctx
// carries, for a call into a dependency such as the database. It returns
// ctx carrying the span and the function that ends it, recording err (nil
// on success) as the span's error status and attrs as its attributes.
// A call made outside any span, such as a readiness check, starts no trace
// of its own: ctx is returned as is and the end does nothing.
func (t *Tracer) StartClientSpan(ctx context.Context, name string) (context.Context, func(err error, attrs map[string]string)) {
	if !trace.SpanContextFromContext(ctx).IsValid() {
		return ctx, func(error, map[string]string) {}
	}
	ctx, span := t.tracer.Start(ctx, name, trace.WithSpanKind(trace.SpanKindClient))
	return ctx, func(err error, attrs map[string]string) {
		for k, v := range attrs {
			span.SetAttributes(attribute.String(k, v))
		}
		if err != nil {
			span.SetStatus(codes.Error, err.Error())
		}
		span.End()
	}
}
