package service

import (
	"bytes"
	"context"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// Only a recorded compaction from an opted-out account restricts a continuation.
// A session's last ordinary account is not evidence of who created its summary.
type openAICompactionHistoryReader interface {
	IsolatedOpenAICompactionOwner(ctx context.Context, userID, keyID, groupID int64, sessionID string) (int64, error)
}

// OpenAICompactionRoute applies to one turn. It never grants an account
// permission to bypass model, group, quota or previous-response ownership.
type OpenAICompactionRoute struct {
	generate bool
	ownerID  int64
}

type openAICompactionRouteKey struct{}

func (r OpenAICompactionRoute) WithContext(ctx context.Context) context.Context {
	if r == (OpenAICompactionRoute{}) {
		return ctx
	}
	return context.WithValue(ctx, openAICompactionRouteKey{}, r)
}

func (r OpenAICompactionRoute) Allows(a *Account) bool {
	if a == nil || (r.ownerID != 0 && r.ownerID != a.ID) {
		return false
	}
	return !r.generate || a.GetOpenAICompactMode() != OpenAICompactModeForceOff
}

// Check before managed connection or BPS shortcuts and again at admission.
// Probe results and compact_model_mapping still apply to the legacy path only.
func openAICompactionAllowed(ctx context.Context, account *Account, capability OpenAIEndpointCapability, generating bool) bool {
	route, _ := ctx.Value(openAICompactionRouteKey{}).(OpenAICompactionRoute)
	route.generate = route.generate || generating || capability == OpenAIEndpointCapabilityResponsesCompact
	return route.Allows(account)
}

// Distinguish a request for a new summary from the replay of an existing
// summary. An encrypted reasoning item alone must not change routing.
func openAICompactionSignals(body []byte) (generate, history bool) {
	if !bytes.Contains(body, []byte("compaction")) && !JSONMayEscapePlainASCII(body) {
		return false, false
	}
	root := openAIRequestPayloadView(body)
	for _, entry := range root.Get("context_management").Array() {
		if entry.Get("type").String() == "compaction" {
			generate = true
			break
		}
	}
	input := root.Get("input")
	if input.IsArray() {
		input.ForEach(func(_, item gjson.Result) bool {
			switch item.Get("type").String() {
			case "compaction_trigger":
				generate = true
			case "compaction", "compaction_summary":
				encrypted := item.Get("encrypted_content")
				history = history || (encrypted.Type == gjson.String && encrypted.String() != "")
			}
			return !generate || !history
		})
	}
	return generate, history
}

// OpenAICompactionRoute resolves historical ownership before scheduling, once
// per HTTP request or WS turn. No request contents are stored. Only use the
// explicit, tenant-scoped identity persisted by usage logging.
func (s *OpenAIGatewayService) OpenAICompactionRoute(ctx context.Context, c *gin.Context, key *APIKey, body []byte, compact bool) (OpenAICompactionRoute, error) {
	generate, history := openAICompactionSignals(body)
	route := OpenAICompactionRoute{generate: compact || generate}
	if !history || s == nil || key == nil || key.ID <= 0 || key.UserID <= 0 {
		return route, nil
	}
	reader, ok := s.usageLogRepo.(openAICompactionHistoryReader)
	if !ok {
		return route, nil
	}
	session := ExtractOpenAIClientSessionID(c, body)
	if parent, ok := openAIGuardianParentAffinityFromContext(ctx); ok && parent.parentSessionID != "" {
		session = parent.parentSessionID
	}
	if session == "" {
		return route, nil
	}
	lookup, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	owner, err := reader.IsolatedOpenAICompactionOwner(lookup, key.UserID, key.ID, derefGroupID(key.GroupID), session)
	if err != nil {
		return route, err
	}
	route.ownerID = owner
	return route, nil
}
