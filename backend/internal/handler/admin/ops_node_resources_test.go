package admin

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestOpsHostResourcesSnapshot(t *testing.T) {
	now := time.Date(2026, 12, 15, 4, 45, 54, 0, time.UTC)
	data := `{"captured_at":"2026-12-15T04:45:54Z","cores":8,"host":{"used_bytes":200,"limit_bytes":1000,"cpu_percent":10},"gateway":{"used_bytes":30,"limit_bytes":400},"postgres":{"used_bytes":40,"limit_bytes":null},"other":"private"}`
	live := decodeNodeResources(strings.NewReader(data), now)
	if live.Cores != 8 || live.Host == nil || *live.Host.CPUPercent != 10 || live.Application != nil || live.Postgres.LimitBytes != nil || live.Gateway.CPUPercent != nil {
		t.Fatalf("unexpected resource snapshot: %+v", live)
	}
	b, _ := json.Marshal(live)
	if strings.Contains(string(b), "private") {
		t.Fatal("unexpected fields escaped the allowlist")
	}
	for _, v := range []string{"", data + "x", strings.Repeat(" ", 8200) + data, strings.Replace(data, "04:45:54", "04:44:00", 1), strings.Replace(data, "04:45:54", "04:46:54", 1), strings.Replace(data, "1000", "0", 1)} {
		if decodeNodeResources(strings.NewReader(v), now).Host != nil {
			t.Error("invalid, stale or future reading accepted")
		}
	}
}

func TestCombinedHostResources(t *testing.T) {
	now := time.Date(2026, 12, 15, 4, 45, 54, 0, time.UTC)
	data := `{"captured_at":"2026-12-15T04:45:54Z","cores":8,"combined":true,"host":{"used_bytes":200,"limit_bytes":1000},"application":{"used_bytes":100,"limit_bytes":500}}`
	snap := decodeNodeResources(strings.NewReader(data), now)
	if !snap.Combined || snap.Gateway != nil || snap.Application == nil || snap.Application.UsedBytes != 100 {
		t.Fatalf("unexpected combined snapshot: %+v", snap)
	}
	buf, err := json.Marshal(snap)
	if err != nil || !strings.Contains(string(buf), `"combined":true`) {
		t.Fatal("combined flag missing")
	}
}

func TestOpsHostResourcesCompatibility(t *testing.T) {
	t.Setenv("OPS_HOST_RESOURCES", "")
	overview := &service.OpsDashboardOverview{SuccessCount: 77}
	a, _ := json.Marshal(overview)
	b, _ := json.Marshal(dashboardWithResources(overview))
	if string(a) != string(b) {
		t.Fatal("disabled resource monitor must preserve original response")
	}
	t.Setenv("OPS_HOST_RESOURCES", "1")
	c, _ := json.Marshal(dashboardWithResources(overview))
	if !strings.Contains(string(c), `"node_resources":`) || !strings.Contains(string(c), `"success_count":77`) {
		t.Fatal("new field must coexist with old overview")
	}
}
