//go:build unit

package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type largeRequestAccounts struct{ service.AccountRepository }

func (largeRequestAccounts) GetByIDs(context.Context, []int64) ([]*service.Account, error) {
	parent := int64(20)
	return []*service.Account{
		{ID: 20, Platform: service.PlatformOpenAI, Type: service.AccountTypeOAuth},
		{ID: 30, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey},
		{ID: 40, Platform: service.PlatformGrok},
		{ID: 50, Platform: service.PlatformOpenAI, ParentAccountID: &parent},
	}, nil
}

func TestAutoConfigLargeRequestRouting(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &opsHandlerWritableSettings{raw: `{"priority":6}`}
	cfg := &config.Config{}
	cfg.Runtime.Role = config.RuntimeRoleGateway
	svc := service.ProvideAccountOpsService(repo, opsHandlerQueue{}, nil, largeRequestAccounts{}, modelBillingHandlerGroups{}, cfg, nil, nil, nil, nil, nil)
	svc.Stop()
	handler := NewAccountOpsHandler(svc, nil)
	router := gin.New()
	router.PUT("/config", handler.SaveAutoConfig)
	router.GET("/config", handler.GetAutoConfig)
	save := func(body string, status int) {
		t.Helper()
		before := repo.raw
		r := httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		require.Equal(t, status, w.Code, w.Body.String())
		if status != 200 {
			require.Equal(t, before, repo.raw)
		}
	}
	save(`{"openai_large_request_routing":{"enabled":true,"threshold_mib":48,"account_ids":[30,20]}}`, 200)
	save(`{"priority":7}`, 200)
	read := httptest.NewRecorder()
	router.ServeHTTP(read, httptest.NewRequest(http.MethodGet, "/config", nil))
	require.Equal(t, 200, read.Code)
	var response struct {
		Data service.OAuthAutoConfig `json:"data"`
	}
	require.NoError(t, json.Unmarshal(read.Body.Bytes(), &response))
	require.Equal(t, service.OpenAILargeRequestRoutingConfig{Enabled: true, ThresholdMiB: 48, AccountIDs: []int64{30, 20}}, response.Data.OpenAILargeRequestRouting)
	for _, invalid := range []string{`null`, `{"threshold_mib":0}`, `{"threshold_mib":1.1}`, `{"threshold_mib":4097}`, `{"threshold_mib":null}`, `{"enabled":null}`, `{"account_ids":null}`, `{"account_ids":[]}`, `{"account_ids":[20,20]}`, `{"account_ids":[-1]}`, `{"account_ids":[40]}`, `{"account_ids":[50]}`, `{"account_ids":[123]}`} {
		save(`{"openai_large_request_routing":`+invalid+`}`, 400)
	}
	save(`{"openai_large_request_routing":{"enabled":false,"account_ids":[]}}`, 200)
}
