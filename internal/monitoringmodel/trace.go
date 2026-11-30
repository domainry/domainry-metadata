package monitoringmodel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"

	"github.com/domainry/domainry-foundation/requestcontext"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const MetadataProjectionSyncOperation = "metadata.projection.sync"

var traceErrorCodePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

func ProjectionExecutionID(installationID, owner, sourceKind, sourceID string) string {
	digest := sha256.Sum256([]byte(strings.TrimSpace(installationID) + "\x00" + strings.TrimSpace(owner) + "\x00" + strings.TrimSpace(sourceKind) + "\x00" + strings.TrimSpace(sourceID)))
	return "metadataprojection_" + hex.EncodeToString(digest[:])
}

func ProjectionContentReference(executionID string) string {
	digest := sha256.Sum256([]byte(strings.TrimSpace(executionID)))
	return "projection:" + hex.EncodeToString(digest[:])
}

func StartProjectionSpan(ctx context.Context, executionID string) (context.Context, trace.Span) {
	ctx = requestcontext.WithOwnerExecutionID(ctx, executionID)
	return otel.Tracer("github.com/domainry/domainry-metadata/projection").Start(ctx, MetadataProjectionSyncOperation,
		trace.WithSpanKind(trace.SpanKindInternal),
		trace.WithAttributes(
			attribute.String("domainry.owner", "metadata"),
			attribute.String("domainry.module", "metadata"),
			attribute.String("domainry.operation.key", MetadataProjectionSyncOperation),
			attribute.String("domainry.operation.kind", "projection"),
			attribute.String("domainry.span.kind", "metadata"),
			attribute.String("domainry.execution_id", executionID),
			attribute.String("domainry.content.reference", ProjectionContentReference(executionID)),
		),
	)
}

func FinishProjectionSpan(span trace.Span, err error) {
	if span == nil {
		return
	}
	outcome := "synchronized"
	if err != nil {
		code := ProjectionTraceErrorCode(err)
		outcome = "error"
		span.SetStatus(codes.Error, code)
		span.SetAttributes(
			attribute.String("domainry.error.code", code),
			attribute.String("domainry.error.kind", "metadata_projection"),
		)
	}
	span.SetAttributes(attribute.String("domainry.outcome", outcome))
	span.End()
}

func ProjectionTraceErrorCode(err error) string {
	const fallback = "metadata.projection_failed"
	if err == nil {
		return fallback
	}
	var coded interface{ ErrorCode() string }
	if errors.As(err, &coded) {
		candidate := strings.TrimSpace(coded.ErrorCode())
		if traceErrorCodePattern.MatchString(candidate) {
			return candidate
		}
	}
	return fallback
}
