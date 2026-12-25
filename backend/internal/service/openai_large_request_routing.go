package service

import (
	"context"
	"slices"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type OpenAILargeRequestRoutingConfig struct {
	Enabled      bool    `json:"enabled"`
	ThresholdMiB int     `json:"threshold_mib"`
	AccountIDs   []int64 `json:"account_ids"`
}

func DefaultOpenAILargeRequestRoutingConfig() OpenAILargeRequestRoutingConfig {
	return OpenAILargeRequestRoutingConfig{ThresholdMiB: 32, AccountIDs: []int64{}}
}

func (c OpenAILargeRequestRoutingConfig) Validate() error {
	if c.ThresholdMiB < 1 || c.ThresholdMiB > 4096 {
		return infraerrors.BadRequest("LARGE_REQUEST_THRESHOLD_INVALID", "large request threshold must be an integer from 1 to 4096 MiB")
	}
	if (c.Enabled && len(c.AccountIDs) == 0) || len(c.AccountIDs) > 200 {
		return infraerrors.BadRequest("LARGE_REQUEST_ACCOUNTS_INVALID", "choose up to 200 accounts and at least one when routing is enabled")
	}
	seen := make(map[int64]bool, len(c.AccountIDs))
	for _, id := range c.AccountIDs {
		if id <= 0 || seen[id] {
			return infraerrors.BadRequest("LARGE_REQUEST_ACCOUNTS_INVALID", "large request account IDs must be positive and unique")
		}
		seen[id] = true
	}
	return nil
}

func (s *AccountOpsService) validateLargeRequestAccounts(ctx context.Context, c OpenAILargeRequestRoutingConfig) error {
	if !c.Enabled {
		return nil
	}
	if s.accounts == nil {
		return infraerrors.ServiceUnavailable("LARGE_REQUEST_ACCOUNTS_UNAVAILABLE", "account repository unavailable")
	}
	accounts, err := s.accounts.GetByIDs(ctx, c.AccountIDs)
	if err != nil {
		return err
	}
	valid := make(map[int64]bool, len(accounts))
	for _, account := range accounts {
		if account != nil && account.IsOpenAI() && !account.IsShadow() {
			valid[account.ID] = true
		}
	}
	for _, id := range c.AccountIDs {
		if !valid[id] {
			return infraerrors.BadRequest("LARGE_REQUEST_ACCOUNTS_INVALID", "select existing OpenAI accounts without a shadow parent")
		}
	}
	return nil
}

// Publish once per configuration refresh. In-flight retries keep the exact
// same sorted target list even if the administrator edits or disables it.
type openAILargeRequestRoute struct {
	thresholdBytes int64
	accountIDs     []int64
}

func (s *AccountOpsService) publishLargeRequestRoute(c OpenAILargeRequestRoutingConfig) {
	if !c.Enabled {
		s.largeRequestRoute.Store(nil)
		return
	}
	ids := slices.Clone(c.AccountIDs)
	slices.Sort(ids)
	s.largeRequestRoute.Store(&openAILargeRequestRoute{int64(c.ThresholdMiB) << 20, ids})
}

type openAILargeRequestRouteKey struct{}

// WithOpenAILargeRequestRouting receives the complete decoded HTTP body size
// before model mapping or attempt-specific rewrites. Never mutate a shared key.
func (s *OpenAIGatewayService) WithOpenAILargeRequestRouting(ctx context.Context, platform string, bodyBytes int) context.Context {
	if platform != PlatformOpenAI || s == nil || s.accountOps == nil {
		return ctx
	}
	route := s.accountOps.largeRequestRoute.Load()
	if route == nil || int64(bodyBytes) <= route.thresholdBytes {
		return ctx
	}
	return context.WithValue(ctx, openAILargeRequestRouteKey{}, route)
}

func largeRequestRoute(ctx context.Context) *openAILargeRequestRoute {
	route, _ := ctx.Value(openAILargeRequestRouteKey{}).(*openAILargeRequestRoute)
	return route
}

func OpenAILargeRequestRouted(ctx context.Context) bool {
	return largeRequestRoute(ctx) != nil
}

func largeRequestAllowsAccount(ctx context.Context, account *Account) bool {
	route := largeRequestRoute(ctx)
	if route == nil {
		return true
	}
	_, found := slices.BinarySearch(route.accountIDs, account.ID)
	return found && account.IsOpenAI() && !account.IsShadow()
}

// Ordinary stickiness is a preference. Leave it intact for the next small
// request. Explicit strict-affinity groups still require their atomic claim.
func (s *OpenAIGatewayService) preserveLargeRequestSticky(ctx context.Context, groupID *int64) bool {
	body, _ := ctx.Value(openAIHTTPBodyKey{}).(*openAIHTTPBody)
	preserve := OpenAILargeRequestRouted(ctx) || (body != nil && body.preserveSticky.Load())
	return preserve && !s.strictOpenAISessionAffinity(groupID, PlatformOpenAI, "")
}
