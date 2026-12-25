package service

import (
	"context"
	"encoding/json"
	"math"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/billingcurrency"
	"golang.org/x/sync/errgroup"
)

// The report can read usage only for explicitly bound, opted-in API keys.
// Never retain credentials, upstream payloads or wallet balances in reports.
type ProfitKeyTarget struct {
	AccountID       int64  `json:"account_id"`
	ChannelID       int64  `json:"channel_id"`
	ProviderID      int64  `json:"provider_id"`
	Revision        int64  `json:"revision"`
	BindingRevision int64  `json:"binding_revision"`
	Site            string `json:"-"`
}

type ProfitKeySpend struct {
	ProfitKeyTarget
	Model    string  `json:"model"`
	Amount   float64 `json:"amount"`
	Requests int64   `json:"requests"`
}
type profitKeySpendContext struct{}

func ProfitKeySpendJSON(ctx context.Context) (string, error) {
	rows, _ := ctx.Value(profitKeySpendContext{}).([]ProfitKeySpend)
	if len(rows) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(rows)
	return string(b), err
}

type profitKeyTargetReader interface {
	ProfitKeyTargets(context.Context, UpstreamOperationsFilter) ([]ProfitKeyTarget, error)
}

type keySpendWindow struct {
	start, end string
	days       int
	today      bool
	byModel    bool
}

func keyUsageWindow(f UpstreamOperationsFilter, now time.Time) (keySpendWindow, bool) {
	var w keySpendWindow
	first, _ := ProfitConsumptionDay(f.From)
	last, after := ProfitConsumptionDay(f.Until.Add(-time.Nanosecond))
	today, tomorrow := ProfitConsumptionDay(now)
	if !f.AccountUsage || f.GroupID != 0 || f.Upstream != "" || !f.From.Equal(first) || !f.Until.After(first) || f.Until.After(tomorrow) {
		return w, false
	}
	if !f.Until.Equal(after) && (!last.Equal(today) || f.Until.Before(now.Add(-ProfitWalletTodaySkew)) || f.Until.After(now.Add(time.Minute))) {
		return w, false
	}
	w.days = int(today.Sub(first)/(24*time.Hour)) + 1
	if w.days < 1 || w.days > 90 {
		return w, false
	}
	w.start, w.end = first.Format("2006-01-02"), last.Format("2006-01-02")
	w.today = first.Equal(today)
	w.byModel = f.Dimension == "model" || f.Model != ""
	return w, true
}

func (w keySpendWindow) endpoint(base string) string {
	q := url.Values{"days": {strconv.Itoa(w.days)}, "start_date": {w.start}, "end_date": {w.end}, "timezone": {"Asia/Shanghai"}}
	return buildOpenAIEndpointURL(base, upstreamBalanceProbePath) + "?" + q.Encode()
}

type keyCostItem struct {
	Date     string   `json:"date"`
	Model    string   `json:"model"`
	Amount   *float64 `json:"actual_cost"`
	Requests *int64   `json:"requests"`
}

func (i keyCostItem) valid() bool {
	return i.Amount != nil && *i.Amount >= 0 && *i.Amount <= 1e12 && i.Requests != nil && *i.Requests >= 0 && *i.Requests <= 1e12 && (*i.Requests > 0 || *i.Amount == 0)
}

// A whole-day or model total is never prorated. A missing day, an incomplete
// breakdown or a malformed response falls back to the local price estimate.
func (w keySpendWindow) decode(body []byte, t ProfitKeyTarget) []ProfitKeySpend {
	var resp struct {
		Valid  bool          `json:"isValid"`
		Daily  []keyCostItem `json:"daily_usage"`
		Models []keyCostItem `json:"model_stats"`
		Usage  struct {
			Today keyCostItem `json:"today"`
		} `json:"usage"`
	}
	if json.Unmarshal(body, &resp) != nil || !resp.Valid {
		return nil
	}
	total := ProfitKeySpend{ProfitKeyTarget: t}
	seen := map[string]bool{}
	for _, day := range resp.Daily {
		if day.Date < w.start || day.Date > w.end {
			continue
		}
		if !day.valid() || seen[day.Date] {
			return nil
		}
		seen[day.Date] = true
		total.Amount += *day.Amount
		total.Requests += *day.Requests
	}
	if len(resp.Daily) == 0 && w.today && resp.Usage.Today.valid() {
		total.Amount = *resp.Usage.Today.Amount
		total.Requests = *resp.Usage.Today.Requests
	} else {
		start, _ := time.Parse("2006-01-02", w.start)
		end, _ := time.Parse("2006-01-02", w.end)
		for day := start; !day.After(end); day = day.AddDate(0, 0, 1) {
			if !seen[day.Format("2006-01-02")] {
				return nil
			}
		}
	}
	if total.Requests == 0 {
		return nil
	}
	if !w.byModel {
		return []ProfitKeySpend{total}
	}
	rows := make([]ProfitKeySpend, 0, len(resp.Models))
	var cost float64
	var n int64
	models := map[string]bool{}
	for _, m := range resp.Models {
		if !m.valid() || strings.TrimSpace(m.Model) == "" || len(m.Model) > 200 || strings.ContainsRune(m.Model, 0) || models[m.Model] {
			return nil
		}
		models[m.Model] = true
		cost += *m.Amount
		n += *m.Requests
		if *m.Requests > 0 {
			rows = append(rows, ProfitKeySpend{ProfitKeyTarget: t, Model: m.Model, Amount: *m.Amount, Requests: *m.Requests})
		}
	}
	if n != total.Requests || math.Abs(cost-total.Amount) > 0.00001 {
		return nil
	}
	return rows
}

// Run before opening the SQL report transaction. The existing probe transport
// enforces account routing, upstream validation, no redirects and read limits.
// This GET does not run the normal rate/group synchronization code.
func (s *ChannelService) WithProfitKeyUsage(ctx context.Context, p *UpstreamBillingProbeService, f UpstreamOperationsFilter) context.Context {
	if p == nil || p.accountRepo == nil || !billingcurrency.Enabled() {
		return ctx
	}
	repo, ok := s.repo.(profitKeyTargetReader)
	if !ok {
		return ctx
	}
	now := p.currentTime()
	w, ok := keyUsageWindow(f, now)
	if !ok {
		return ctx
	}
	budget, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	targets, err := repo.ProfitKeyTargets(budget, f)
	if err != nil || len(targets) == 0 {
		return ctx
	}
	ids := make([]int64, 0, len(targets))
	byID := make(map[int64]ProfitKeyTarget, len(targets))
	for _, t := range targets {
		ids = append(ids, t.AccountID)
		byID[t.AccountID] = t
	}
	accounts, err := p.accountRepo.GetByIDs(budget, ids)
	if err != nil {
		return ctx
	}
	var mu sync.Mutex
	var charges []ProfitKeySpend
	var group errgroup.Group
	group.SetLimit(4)
	for _, a := range accounts {
		if budget.Err() != nil {
			break
		}
		if a == nil || a.Type != AccountTypeAPIKey || !upstreamBillingProbeEnabled(a) {
			continue
		}
		t, ok := byID[a.ID]
		if !ok {
			continue
		}
		group.Go(func() error {
			if budget.Err() != nil {
				return nil
			}
			target, base, err := p.billingProbeTarget(a)
			if err != nil || upstreamBillingProbeTargetIsOfficialAPI(base) || ProviderProfitSiteKey(base) == "" || ProviderProfitSiteKey(base) != ProviderProfitSiteKey(t.Site) {
				return nil
			}
			result := p.fetchUpstreamProbeBody(budget, a, target, w.endpoint(base), upstreamBalanceProbeMaxBodyBytes, 4*time.Second)
			if result.failure != "" || result.statusCode != 200 {
				return nil
			}
			items := w.decode(result.body, t)
			mu.Lock()
			charges = append(charges, items...)
			mu.Unlock()
			return nil
		})
	}
	_ = group.Wait()
	if len(charges) == 0 {
		return ctx
	}
	return context.WithValue(ctx, profitKeySpendContext{}, charges)
}
