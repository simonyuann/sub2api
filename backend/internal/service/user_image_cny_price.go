package service

import (
	"encoding/json"
	"math"
	"os"
	"strconv"
)

// applyUserImageCNYPrice changes only the customer's charge after normal USD
// pricing and FX conversion. Upstream costs and all other requests stay intact.
// Configuration is keyed by immutable user ID, then exact image model name.
func applyUserImageCNYPrice(cost *CostBreakdown, userID int64, model string, count int, imageEndpoint bool) bool {
	if cost == nil || cost.BillingCurrency != "CNY" || !imageEndpoint || count <= 0 || cost.BillingMode != string(BillingModeImage) {
		return false
	}
	raw := os.Getenv("SUB2API_USER_IMAGE_PRICES_CNY")
	if raw == "" {
		return false
	}
	var prices map[string]map[string]float64
	if json.Unmarshal([]byte(raw), &prices) != nil {
		return false
	}
	price, ok := prices[strconv.FormatInt(userID, 10)][model]
	if !ok || price <= 0 || math.IsNaN(price) || math.IsInf(price, 0) {
		return false
	}
	amount := price * float64(count)
	if math.IsInf(amount, 0) {
		return false
	}
	cost.ActualCost = amount
	return true
}
