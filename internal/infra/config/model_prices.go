package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
)

func FloatPtr(v float64) *float64 { return &v }

// ModelPrice 定义单个模型的百万 Token 单价；指针为 nil 表示未定价，为 0 表示免费。
type ModelPrice struct {
	Model                 string   `json:"model"`
	InputPerMillion       *float64 `json:"input_per_million"`
	OutputPerMillion      *float64 `json:"output_per_million"`
	CachedInputPerMillion *float64 `json:"cached_input_per_million"`
}

func cloneModelPrices(in []ModelPrice) []ModelPrice {
	if len(in) == 0 {
		return slices.Clone(in)
	}
	out := make([]ModelPrice, len(in))
	for i, p := range in {
		out[i] = ModelPrice{
			Model:                 p.Model,
			InputPerMillion:       cloneFloat64Ptr(p.InputPerMillion),
			OutputPerMillion:      cloneFloat64Ptr(p.OutputPerMillion),
			CachedInputPerMillion: cloneFloat64Ptr(p.CachedInputPerMillion),
		}
	}
	return out
}

// DefaultModelPrices 返回覆盖全部内置模型（defaultModels 与 builtinModelSpecs）的默认按量付费价格表。
// 官方参考来源：https://ai.google.dev/gemini-api/docs/pricing（Standard Paid Tier，USD / 1M tokens，参考时间：2026-12）。
// 取价口径：
//   - 文本模型：采用标准文本/多模态输入价、输出价（含思考 token）与上下文缓存读取价；
//     分档长上下文模型（gemini-3.1-pro-preview*、gemini-2.5-pro）采用 <=200K 标准档位单价；
//     限时过渡价模型（gemini-3.8/3.7/3.6-flash 与 gemini-3.8-flash*-tts）采用 2026-12 当前生效标准价（注释标注 2027-01-01 调整后单价）。
//   - 图像模型：InputPerMillion 为文本/图像输入单价；OutputPerMillion 采用官方图像输出 token 单价（贴合生图实际消耗主导项），
//     并在注释中注明文本/思考输出单价与各分辨率单图等效价；图像模型不支持上下文缓存，CachedInputPerMillion 为 nil。
//   - 音频 TTS 模型：InputPerMillion 为文本输入单价，OutputPerMillion 为音频输出 token 单价；无上下文缓存能力，CachedInputPerMillion 为 nil。
func DefaultModelPrices() []ModelPrice {
	return []ModelPrice{
		// ── Gemini 4 / Helium 文本系列（仅支持隐式缓存，缓存读取 0.05x）──
		{
			// Gemini 4 Argon（沿用同 Carbon 口径）
			Model:                 "gemini-4-argon",
			InputPerMillion:       FloatPtr(4),
			OutputPerMillion:      FloatPtr(20),
			CachedInputPerMillion: FloatPtr(0.2),
		},
		{
			// Gemini 4 Carbon：Standard $4.00 / $20.00 / 隐式缓存 $0.20
			Model:                 "gemini-4-carbon",
			InputPerMillion:       FloatPtr(4),
			OutputPerMillion:      FloatPtr(20),
			CachedInputPerMillion: FloatPtr(0.2),
		},
		{
			// Gemini 4 Neon：Standard $3.00 / $15.00 / 隐式缓存 $0.15
			Model:                 "gemini-4-neon",
			InputPerMillion:       FloatPtr(3),
			OutputPerMillion:      FloatPtr(15),
			CachedInputPerMillion: FloatPtr(0.15),
		},
		{
			// Gemini 4 Hydrogen：Standard $1.50 / $7.50 / 隐式缓存 $0.075
			Model:                 "gemini-4-hydrogen",
			InputPerMillion:       FloatPtr(1.5),
			OutputPerMillion:      FloatPtr(7.5),
			CachedInputPerMillion: FloatPtr(0.075),
		},
		{
			// Gemini Helium：Standard $1.50 / $7.50 / 隐式缓存 $0.075
			Model:                 "gemini-helium",
			InputPerMillion:       FloatPtr(1.5),
			OutputPerMillion:      FloatPtr(7.5),
			CachedInputPerMillion: FloatPtr(0.075),
		},

		// ── Gemini 3.x 文本系列 ──
		{
			// Gemini 3.8 Flash：截至 2026-12-31 为 $0.75 / $3.75 / $0.075（2027-01-01 起 $1.50 / $7.50 / $0.15）
			Model:                 "gemini-3.8-flash",
			InputPerMillion:       FloatPtr(0.75),
			OutputPerMillion:      FloatPtr(3.75),
			CachedInputPerMillion: FloatPtr(0.075),
		},
		{
			// Gemini 3.7 Flash：同 3.8 Flash 当前口径（截至 2026-12-31 为 $0.75 / $3.75 / $0.075）
			Model:                 "gemini-3.7-flash",
			InputPerMillion:       FloatPtr(0.75),
			OutputPerMillion:      FloatPtr(3.75),
			CachedInputPerMillion: FloatPtr(0.075),
		},
		{
			// Gemini 3.6 Flash：截至 2026-12-31 为 $0.75 / $3.75 / $0.075（2027-01-01 起 $1.50 / $7.50 / $0.15）
			Model:                 "gemini-3.6-flash",
			InputPerMillion:       FloatPtr(0.75),
			OutputPerMillion:      FloatPtr(3.75),
			CachedInputPerMillion: FloatPtr(0.075),
		},
		{
			// Gemini 3.5 Flash：历史 Standard $1.50 / $9.00 / $0.15
			Model:                 "gemini-3.5-flash",
			InputPerMillion:       FloatPtr(1.5),
			OutputPerMillion:      FloatPtr(9),
			CachedInputPerMillion: FloatPtr(0.15),
		},
		{
			// Gemini 3.5 Flash-Lite：Standard $0.30 / $2.50 / $0.03
			Model:                 "gemini-3.5-flash-lite",
			InputPerMillion:       FloatPtr(0.3),
			OutputPerMillion:      FloatPtr(2.5),
			CachedInputPerMillion: FloatPtr(0.03),
		},
		{
			// Gemini 3.1 Pro Preview：<=200K 档位 $2.00 / $12.00 / $0.20（>200K 档位 $4.00 / $18.00 / $0.40）
			Model:                 "gemini-3.1-pro-preview",
			InputPerMillion:       FloatPtr(2),
			OutputPerMillion:      FloatPtr(12),
			CachedInputPerMillion: FloatPtr(0.2),
		},
		{
			// Gemini 3.1 Pro Preview CustomTools：与 gemini-3.1-pro-preview 同价（<=200K 档位）
			Model:                 "gemini-3.1-pro-preview-customtools",
			InputPerMillion:       FloatPtr(2),
			OutputPerMillion:      FloatPtr(12),
			CachedInputPerMillion: FloatPtr(0.2),
		},
		{
			// Gemini 3.1 Flash-Lite：Standard $0.25（音频 $0.50）/ $1.50 / $0.025（音频 $0.05）
			Model:                 "gemini-3.1-flash-lite",
			InputPerMillion:       FloatPtr(0.25),
			OutputPerMillion:      FloatPtr(1.5),
			CachedInputPerMillion: FloatPtr(0.025),
		},
		{
			// Gemini 3 Flash Preview：Standard $0.50（音频 $1.00）/ $3.00 / $0.05（音频 $0.10）
			Model:                 "gemini-3-flash-preview",
			InputPerMillion:       FloatPtr(0.5),
			OutputPerMillion:      FloatPtr(3),
			CachedInputPerMillion: FloatPtr(0.05),
		},

		// ── Gemini 2.5 文本系列 ──
		{
			// Gemini 2.5 Pro：归档 Standard <=200K 档位 $1.25 / $10.00 / $0.125（>200K 档位 $2.50 / $15.00 / $0.25）
			Model:                 "gemini-2.5-pro",
			InputPerMillion:       FloatPtr(1.25),
			OutputPerMillion:      FloatPtr(10),
			CachedInputPerMillion: FloatPtr(0.125),
		},
		{
			// Gemini 2.5 Flash：归档 Standard $0.30 / $2.50 / $0.03
			Model:                 "gemini-2.5-flash",
			InputPerMillion:       FloatPtr(0.3),
			OutputPerMillion:      FloatPtr(2.5),
			CachedInputPerMillion: FloatPtr(0.03),
		},
		{
			// Gemini 2.5 Flash-Lite：Standard $0.10（音频 $0.30）/ $0.40 / $0.01（音频 $0.03）
			Model:                 "gemini-2.5-flash-lite",
			InputPerMillion:       FloatPtr(0.1),
			OutputPerMillion:      FloatPtr(0.4),
			CachedInputPerMillion: FloatPtr(0.01),
		},

		// ── Gemini 图像生成系列（OutputPerMillion 取图像输出 token 单价；无上下文缓存）──
		{
			// Nano Banana 3：输入 $1.50；图像输出 $30.00/1M（文本/思考 $7.50/1M；1K≈$0.0336, 2K≈$0.0504, 4K≈$0.113, 8K≈$0.3402）
			Model:                 "gemini-nano-banana-3",
			InputPerMillion:       FloatPtr(1.5),
			OutputPerMillion:      FloatPtr(30),
			CachedInputPerMillion: nil,
		},
		{
			// Nano Banana 2.1：输入 $1.50；图像输出 $30.00/1M（文本/思考 $7.50/1M；1K≈$0.0336, 2K≈$0.0504, 4K≈$0.113）
			Model:                 "gemini-nano-banana-2.1",
			InputPerMillion:       FloatPtr(1.5),
			OutputPerMillion:      FloatPtr(30),
			CachedInputPerMillion: nil,
		},
		{
			// Gemini 3.1 Flash Image (Nano Banana 2)：输入 $0.50；图像输出 $60.00/1M（文本/思考 $3.00/1M；0.5K≈$0.045, 1K≈$0.067, 2K≈$0.101, 4K≈$0.151）
			Model:                 "gemini-3.1-flash-image",
			InputPerMillion:       FloatPtr(0.5),
			OutputPerMillion:      FloatPtr(60),
			CachedInputPerMillion: nil,
		},
		{
			// Gemini 3.1 Flash-Lite Image (Nano Banana 2 Lite)：输入 $0.25；图像输出 $30.00/1M（文本/思考 $1.50/1M；1K≈$0.0336）
			Model:                 "gemini-3.1-flash-lite-image",
			InputPerMillion:       FloatPtr(0.25),
			OutputPerMillion:      FloatPtr(30),
			CachedInputPerMillion: nil,
		},
		{
			// Gemini 3 Pro Image (Nano Banana Pro)：输入 $2.00；图像输出 $120.00/1M（文本/思考 $12.00/1M；1K/2K≈$0.134, 4K≈$0.24）
			Model:                 "gemini-3-pro-image",
			InputPerMillion:       FloatPtr(2),
			OutputPerMillion:      FloatPtr(120),
			CachedInputPerMillion: nil,
		},
		{
			// Gemini 2.5 Flash Image (Nano Banana)：输入 $0.30；图像输出 $30.00/1M（文本 $2.50/1M；1024px 1290 tokens ≈ $0.039）
			Model:                 "gemini-2.5-flash-image",
			InputPerMillion:       FloatPtr(0.3),
			OutputPerMillion:      FloatPtr(30),
			CachedInputPerMillion: nil,
		},

		// ── Gemini 语音合成 TTS 系列（文本输入 / 音频输出 token 单价；无上下文缓存）──
		{
			// Gemini 3.8 Flash TTS：截至 2026-12-31 为 $0.50 / $9.00（2027-01-01 起 $1.00 / $18.00）
			Model:                 "gemini-3.8-flash-tts",
			InputPerMillion:       FloatPtr(0.5),
			OutputPerMillion:      FloatPtr(9),
			CachedInputPerMillion: nil,
		},
		{
			// Gemini 3.8 Flash-Lite TTS：截至 2026-12-31 为 $0.50 / $6.00（2027-01-01 起 $1.00 / $12.00）
			Model:                 "gemini-3.8-flash-lite-tts",
			InputPerMillion:       FloatPtr(0.5),
			OutputPerMillion:      FloatPtr(6),
			CachedInputPerMillion: nil,
		},
		{
			// Gemini 3.1 Flash TTS Preview：Standard $1.00（文本）/ $20.00（音频）
			Model:                 "gemini-3.1-flash-tts-preview",
			InputPerMillion:       FloatPtr(1),
			OutputPerMillion:      FloatPtr(20),
			CachedInputPerMillion: nil,
		},
		{
			// Gemini 2.5 Flash TTS（同 gemini-2.5-flash-preview-tts）：Standard $0.50（文本）/ $10.00（音频）
			Model:                 "gemini-2.5-flash-tts",
			InputPerMillion:       FloatPtr(0.5),
			OutputPerMillion:      FloatPtr(10),
			CachedInputPerMillion: nil,
		},
		{
			// Gemini 2.5 Pro Preview TTS：Standard $1.00（文本）/ $20.00（音频）
			Model:                 "gemini-2.5-pro-preview-tts",
			InputPerMillion:       FloatPtr(1),
			OutputPerMillion:      FloatPtr(20),
			CachedInputPerMillion: nil,
		},
	}
}

func ParseModelPrices(value any) ([]ModelPrice, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(data, []byte("null")) {
		return []ModelPrice{}, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var prices []ModelPrice
	if err := decoder.Decode(&prices); err != nil {
		return nil, fmt.Errorf("模型价格配置格式无效，应为数组: %w", err)
	}
	seen := make(map[string]bool)
	for i := range prices {
		p := &prices[i]
		p.Model = strings.TrimSpace(p.Model)
		if p.Model == "" || seen[p.Model] {
			return nil, fmt.Errorf("模型名不能为空且不能重复: %q", p.Model)
		}
		seen[p.Model] = true
		for _, rate := range []*float64{p.InputPerMillion, p.OutputPerMillion, p.CachedInputPerMillion} {
			if rate != nil && (*rate < 0 || math.IsInf(*rate, 0) || math.IsNaN(*rate)) {
				return nil, fmt.Errorf("模型单价必须为非负有限数值，留空表示未定价")
			}
		}
	}
	return prices, nil
}

func ModelPrices(c ConfigProvider) []ModelPrice {
	if p, ok := c.(interface{ ModelPrices() []ModelPrice }); ok {
		return p.ModelPrices()
	}
	return []ModelPrice{}
}
func (a configAccessor) ModelPrices() []ModelPrice { return cloneModelPrices(a.load().ModelPrices) }
