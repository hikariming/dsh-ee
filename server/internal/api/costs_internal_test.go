package api

import (
	"math"
	"testing"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

func TestCalculateUsageCost(t *testing.T) {
	cases := []struct {
		name                       string
		price                      store.ModelPrice
		prompt, completion, cached int
		want                       float64
	}{
		{"输入输出", store.ModelPrice{InputPrice: 10, OutputPrice: 20}, 100, 50, 0, 0.002},
		{"缓存价", store.ModelPrice{InputPrice: 10, OutputPrice: 20, CachedInputPrice: 5}, 100, 40, 64, 0.00148},
		{"缓存价未设回落输入价", store.ModelPrice{InputPrice: 10, OutputPrice: 20}, 100, 40, 64, 0.0018},
		{"缓存数不超过 prompt", store.ModelPrice{InputPrice: 10, OutputPrice: 20, CachedInputPrice: 5}, 50, 0, 80, 0.00025},
		{"负数按零", store.ModelPrice{InputPrice: 10, OutputPrice: 20}, -5, -1, -3, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := calculateUsageCost(tc.price, tc.prompt, tc.completion, tc.cached)
			if math.Abs(got-tc.want) > 1e-9 {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestValidModelPrice(t *testing.T) {
	for _, v := range []float64{0, 1, 1_000_000} {
		if !validModelPrice(v) {
			t.Fatalf("%v 应合法", v)
		}
	}
	for _, v := range []float64{-0.01, 1_000_001, math.NaN(), math.Inf(1), math.Inf(-1)} {
		if validModelPrice(v) {
			t.Fatalf("%v 应不合法", v)
		}
	}
}
