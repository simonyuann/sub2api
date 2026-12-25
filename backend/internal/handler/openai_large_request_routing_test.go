//go:build unit

package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type largeRequestQueue struct{ service.AccountOpsRepository }

func (largeRequestQueue) SuppressDisabled(context.Context, service.AccountOpsConfig) error {
	return nil
}

func TestLargeRequestHTTPRouting(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const mib = 1 << 20
	const uploadPath = "/v1/sub2api/upload"
	const responsesPath = "/v1/responses"
	const payload = `{"model":"gpt-5.1","stream":false,"input":"hello"}`
	const chat = `{"model":"gpt-5.1","stream":false,"messages":[{"role":"user","content":"hello"}],"max_tokens":32}`
	for _, tc := range []struct {
		name, path, body string
		size             int
		staged, conflict bool
		calls            []int64
		limitMiB         int
		wantStatus       int
	}{
		{"equal", responsesPath, payload, 2 * mib, false, false, []int64{1, 2}, 0, 0},
		{"over", responsesPath, payload, 2*mib + 1, false, false, []int64{2}, 0, 0},
		{"chunks", responsesPath, payload, 2*mib + 1, true, false, []int64{2}, 0, 0},
		{"key conflict", responsesPath, payload, 2*mib + 1, false, true, nil, 0, 0},
		{"chat", "/v1/chat/completions", chat, 2*mib + 1, false, false, []int64{2}, 0, 0},
		{"messages", "/v1/messages", chat, 2*mib + 1, false, false, []int64{2}, 0, 0},
		{"limit exact", responsesPath, payload, mib, false, false, []int64{1, 2}, 1, 0},
		{"limit smaller than large threshold", responsesPath, payload, mib + 1, false, false, nil, 1, 413},
		{"limit and allowlist", responsesPath, payload, 2*mib + 1, false, false, nil, 2, 413},
		{"limit and disjoint key", responsesPath, payload, 2*mib + 1, false, true, nil, 2, 503},
		{"limit after upload", responsesPath, payload, 2*mib + 1, true, false, nil, 2, 413},
		{"limit on chat", "/v1/chat/completions", chat, mib + 1, false, false, nil, 1, 413},
		{"limit on messages", "/v1/messages", chat, mib + 1, false, false, nil, 1, 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accounts := issue715Accounts()
			for i := range accounts {
				accounts[i].Type = service.AccountTypeAPIKey
				accounts[i].Credentials = map[string]any{"api_key": "fixture"}
				accounts[i].GroupIDs = []int64{3131}
				if tc.limitMiB > 0 {
					accounts[i].Extra = map[string]any{service.OpenAIRequestBodyLimitMiBKey: tc.limitMiB}
				}
			}
			cfg := &config.Config{RunMode: config.RunModeSimple}
			cfg.Runtime.Role = config.RuntimeRoleGateway
			cfg.Gateway.MaxBodySize = 8 * mib
			settings := &issue842Settings{values: map[string]string{
				service.SettingKeyOAuthAutoConfig: `{"openai_large_request_routing":{"enabled":true,"threshold_mib":2,"account_ids":[2]}}`,
			}}
			ops := service.ProvideAccountOpsService(settings, largeRequestQueue{}, nil, nil, nil, cfg, nil, nil, nil, nil, nil)
			ops.Stop()
			upstream := &openAIResponsesFailoverCancelUpstream{}
			gateway := service.ProvideOpenAIGatewayService(service.OpenAIGatewayDependencies{
				Accounts: openAIImagesFailoverAccountRepo{accounts: accounts}, AccountOps: ops, Config: cfg, Billing: service.NewBillingService(cfg, nil),
				Upstream: upstream, Deferred: &service.DeferredService{},
			})
			t.Cleanup(gateway.CloseOpenAIWSPool)
			billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
			t.Cleanup(billing.Stop)
			handler := NewOpenAIGatewayHandler(gateway, service.NewConcurrencyService(nil), billing, service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg), nil, nil, nil, nil, cfg)
			uploads := middleware.NewResponsesUpload(cfg.Gateway.MaxBodySize)
			router := gin.New()
			router.Use(middleware.RequestBodyLimit(cfg.Gateway.MaxBodySize, httputil.NewBodyMemoryBudget(32*mib)), func(c *gin.Context) {
				groupID := int64(3131)
				key := &service.APIKey{ID: 99, GroupID: &groupID, Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, AllowMessagesDispatch: true}, User: &service.User{ID: 100}}
				if tc.conflict {
					key.AllowedAccountIDs = []int64{1}
				}
				c.Set(string(middleware.ContextKeyAPIKey), key)
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 100})
				c.Request = c.Request.WithContext(service.WithAPIKeyGroupConstraint(c.Request.Context(), key))
			})
			router.POST(uploadPath, uploads.Plan)
			router.PUT(uploadPath+"/:ticket/:index", uploads.Put)
			router.POST(responsesPath, uploads.Expand, handler.Responses)
			router.POST("/v1/chat/completions", handler.ChatCompletions)
			router.POST("/v1/messages", handler.Messages)
			send := func(method, path, typ string, b []byte) *httptest.ResponseRecorder {
				t.Helper()
				r := httptest.NewRequest(method, path, bytes.NewReader(b))
				r.ContentLength = -1
				r.Header.Set("Content-Type", typ)
				w := httptest.NewRecorder()
				router.ServeHTTP(w, r)
				return w
			}
			body := append([]byte(tc.body), bytes.Repeat([]byte(" "), tc.size-len(tc.body))...)
			contentType := "application/json"
			if tc.staged {
				hash := func(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
				manifest, err := json.Marshal(gin.H{"size": len(body), "hash": hash(body), "blocks": []string{hash(body[:mib]), hash(body[mib : 2*mib]), hash(body[2*mib:])}})
				require.NoError(t, err)
				plan := send("POST", uploadPath, "application/json", manifest)
				require.Equal(t, 200, plan.Code)
				ticket := gjson.GetBytes(plan.Body.Bytes(), "ticket").String()
				require.Len(t, ticket, 48)
				put := send("PUT", uploadPath+"/"+ticket+"/all", "application/octet-stream", body)
				require.Less(t, put.Code, 300)
				body = []byte(ticket)
				contentType = "application/vnd.aihub.upload-ticket"
			}
			w := send("POST", tc.path, contentType, body)
			require.Equal(t, tc.calls, upstream.calls(), "status %d: %s", w.Code, w.Body.String())
			if tc.wantStatus != 0 {
				require.Equal(t, tc.wantStatus, w.Code, w.Body.String())
				if tc.wantStatus == 413 {
					require.Contains(t, w.Body.String(), service.OpenAIAccountBodyLimitMessage)
				}
			}
			if tc.conflict {
				require.Equal(t, 503, w.Code)
				require.Contains(t, w.Body.String(), "large_request_unavailable")
			}
		})
	}
}
