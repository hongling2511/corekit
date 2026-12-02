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
func (t *Tracer) StartClientSpan(ctx context.Context, name string) (context.Context, func(err error, attrs map[string]string)) {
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

// HasSpan reports whether ctx carries a span, such as a request's or a
// task's.
func (t *Tracer) HasSpan(ctx context.Context) bool {
	return trace.SpanContextFromContext(ctx).IsValid()
}
