package admin

import (
	"encoding/json"
	"io"
	"os"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Restrict the live host snapshot to the two admin dashboard responses.
// Alerts, reports and historical system_metrics keep their original scope.
type opsOverviewWithResources struct {
	*service.OpsDashboardOverview
	NodeResources *nodeResources `json:"node_resources,omitempty"`
}

type resourceReading struct {
	CPUPercent *float64 `json:"cpu_percent"`
	UsedBytes  uint64   `json:"used_bytes"`
	LimitBytes *uint64  `json:"limit_bytes"`
}

type nodeResources struct {
	Combined    bool             `json:"combined,omitempty"`
	CapturedAt  time.Time        `json:"captured_at"`
	Cores       int              `json:"cores"`
	Host        *resourceReading `json:"host"`
	Gateway     *resourceReading `json:"gateway"`
	Application *resourceReading `json:"application"`
	Postgres    *resourceReading `json:"postgres"`
	Redis       *resourceReading `json:"redis"`
}

func dashboardWithResources(overview *service.OpsDashboardOverview) *opsOverviewWithResources {
	if overview == nil {
		return nil
	}
	result := &opsOverviewWithResources{OpsDashboardOverview: overview}
	if os.Getenv("OPS_HOST_RESOURCES") != "1" {
		return result
	}
	// When configured, an empty snapshot signals a collection problem, not zero usage.
	result.NodeResources = &nodeResources{}
	file, err := os.Open("/run/ops-resources/resources.json")
	if err != nil {
		return result
	}
	defer file.Close()
	result.NodeResources = decodeNodeResources(file, time.Now())
	return result
}

func decodeNodeResources(r io.Reader, now time.Time) *nodeResources {
	const maxSnapshot = 8192
	buf, err := io.ReadAll(io.LimitReader(r, maxSnapshot+1))
	var sample nodeResources
	if err != nil || len(buf) > maxSnapshot || json.Unmarshal(buf, &sample) != nil || sample.Cores < 1 ||
		sample.Host == nil || sample.Host.LimitBytes == nil || *sample.Host.LimitBytes == 0 ||
		now.Sub(sample.CapturedAt) > 30*time.Second || sample.CapturedAt.After(now.Add(5*time.Second)) {
		return &nodeResources{}
	}
	return &sample
}
