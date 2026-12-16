package api

import (
	"context"
	"math"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

const maxModelPrice = 1_000_000

// validModelPrice 允许 0（未定价）到上限；NaN/Inf 这类 JSON 之外的值也拒绝。
func validModelPrice(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= maxModelPrice
}

// calculateUsageCost 按「元 / 百万 token」的价格计算一次调用的费用。
// cached 是 prompt 的子集；cached_input_price 为 0 时按普通输入价计算。
func calculateUsageCost(price store.ModelPrice, prompt, completion, cached int) float64 {
	if prompt < 0 {
		prompt = 0
	}
	if completion < 0 {
		completion = 0
	}
	if cached < 0 {
		cached = 0
	}
	if cached > prompt {
		cached = prompt
	}
	cachedPrice := price.CachedInputPrice
	if cachedPrice <= 0 {
		cachedPrice = price.InputPrice
	}
	cost := (float64(prompt-cached)*price.InputPrice +
		float64(cached)*cachedPrice +
		float64(completion)*price.OutputPrice) / 1_000_000
	return math.Round(cost*1_000_000) / 1_000_000
}

// modelUsageCost 读取当前线路价格并计算费用；没有定价或查询失败时按 0 记录，不阻断用量记账。
func (s *Server) modelUsageCost(ctx context.Context, p *store.Provider, model string, prompt, completion, cached int) float64 {
	if p == nil || prompt+completion == 0 {
		return 0
	}
	price, err := s.store.GetModelPrice(ctx, p.ID, model)
	if err != nil {
		if !notFound(err) {
			s.log.Warn("读取模型价格失败", "provider", p.Name, "model", model, "err", err)
		}
		return 0
	}
	return calculateUsageCost(price, prompt, completion, cached)
}
