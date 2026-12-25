package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	OpenAIRequestBodyLimitMiBKey  = "openai_request_body_limit_mib"
	OpenAIAccountBodyLimitCode    = "account_request_body_too_large"
	OpenAIAccountBodyLimitMessage = "Request payload exceeds the size limit of the eligible accounts. Reduce the request size and retry."
)

func validateOpenAIRequestBodyLimit(platform string, extra map[string]any) error {
	raw, supplied := extra[OpenAIRequestBodyLimitMiBKey]
	if !supplied {
		return nil
	}
	var n float64
	invalid := infraerrors.BadRequest("INVALID_OPENAI_REQUEST_BODY_LIMIT", "openai_request_body_limit_mib must be an integer from 0 to 4096 for an OpenAI account")
	switch v := raw.(type) {
	case int, int64, float64:
		n = parseExtraFloat64(raw)
	case json.Number:
		var err error
		if n, err = v.Float64(); err != nil {
			return invalid
		}
	default:
		return invalid
	}
	if platform != PlatformOpenAI || n < 0 || n > 4096 || n != float64(int(n)) {
		return invalid
	}
	return nil
}

func (a *Account) openAIRequestBodyLimitBytes() int64 {
	if a == nil || !a.IsOpenAI() {
		return 0
	}
	return int64(a.getExtraInt(OpenAIRequestBodyLimitMiBKey)) << 20
}

// The large-request allowlist and per-account size limits are independent.
// Track only candidates reaching the size check, after model and access checks.
// A transient failure of a fitting candidate must not be classified as a 413.
type openAIHTTPBodyKey struct{}
type openAIHTTPBody struct {
	size           int64
	oversized      atomic.Bool
	fits           atomic.Bool
	preserveSticky atomic.Bool
}

func (s *OpenAIGatewayService) WithOpenAIHTTPBodyRouting(ctx context.Context, platform string, size int) context.Context {
	if platform != PlatformOpenAI || size <= 0 {
		return ctx
	}
	ctx = s.WithOpenAILargeRequestRouting(ctx, platform, size)
	return context.WithValue(ctx, openAIHTTPBodyKey{}, &openAIHTTPBody{size: int64(size)})
}

func openAIAccountBodyFits(ctx context.Context, account *Account) bool {
	body, _ := ctx.Value(openAIHTTPBodyKey{}).(*openAIHTTPBody)
	if body == nil {
		return true
	}
	if limit := account.openAIRequestBodyLimitBytes(); limit > 0 && body.size > limit {
		body.oversized.Store(true)
		// A size veto is specific to this turn. Keep the original binding
		// even when the large-request allowlist is disabled.
		if sticky, _ := ctx.Value(openAIStickyBindingSnapshotContextKey{}).(*openAIStickyBindingSnapshot); sticky != nil && sticky.accountID == account.ID {
			body.preserveSticky.Store(true)
		}
		return false
	}
	body.fits.Store(true)
	return true
}

func OpenAIAllAccountsOverBodyLimit(ctx context.Context) bool {
	body, _ := ctx.Value(openAIHTTPBodyKey{}).(*openAIHTTPBody)
	return body != nil && body.oversized.Load() && !body.fits.Load()
}

var errOpenAIAccountBodyTooLarge = errors.New(OpenAIAccountBodyLimitMessage)

// The body may grow when converting protocols or inserting instructions.
// Check the final HTTP payload before optional transport compression.
func checkOpenAIOutboundBody(req *http.Request, account *Account) error {
	body, _ := req.Context().Value(openAIHTTPBodyKey{}).(*openAIHTTPBody)
	if req.Method != http.MethodPost || body == nil {
		return nil
	}
	if limit := account.openAIRequestBodyLimitBytes(); limit > 0 && req.ContentLength > limit {
		body.preserveSticky.Store(true)
		return errOpenAIAccountBodyTooLarge
	}
	return nil
}

func openAIAccountBodyLimitFailover() *UpstreamFailoverError {
	return &UpstreamFailoverError{
		StatusCode:        http.StatusRequestEntityTooLarge,
		Stage:             GatewayFailureStageRequestCompatibility,
		Scope:             GatewayFailureScopeAccount,
		Reason:            OpenAIAccountBodyLimitCode,
		NextAccountAction: NextAccountRetry,
		ClientStatusCode:  http.StatusRequestEntityTooLarge,
		ClientMessage:     OpenAIAccountBodyLimitMessage,
	}
}
