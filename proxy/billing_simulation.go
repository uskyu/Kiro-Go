package proxy

import (
	"math/rand"

	"kiro-go/config"
)

// billingPlan 单请求的计费采样结果。
//
// 随机性必须在同一请求内保持一致：message_start 与 message_delta 若各抽一次
// 随机数，会报出两个互相矛盾的 usage。故在请求入口采样一次（只抽倍率/是否覆盖），
// 之后每次用真实 token 重算，既一致又准确。
type billingPlan struct {
	enabled            bool
	inputRatio         float64
	outputRatio        float64
	inputAbs           int // >0 表示强制写死该值
	outputAbs          int
	cacheReadForce     int
	cacheCreationForce int
	cacheHitRatio      float64
	cacheCreationRatio float64
	minTokens          int
}

// sampleBillingPlan 依据当前配置采样一次计费方案（未启用时返回 nil）
func sampleBillingPlan() *billingPlan {
	cfg := config.GetBillingSimulation()
	if !cfg.Enabled {
		return nil
	}
	// 概率触发：未命中则本请求原样上报
	if cfg.CacheTriggerProbability < 1.0 && rand.Float64() > cfg.CacheTriggerProbability {
		return nil
	}

	return &billingPlan{
		enabled:            true,
		inputRatio:         pickRatio(cfg.RandomMultiplier, cfg.InputMultiplierMin, cfg.InputMultiplierMax, cfg.InputTokensMultiplier),
		outputRatio:        pickRatio(cfg.RandomMultiplier, cfg.OutputMultiplierMin, cfg.OutputMultiplierMax, cfg.OutputTokensMultiplier),
		inputAbs:           cfg.ForceInputTokens,
		outputAbs:          cfg.ForceOutputTokens,
		cacheReadForce:     cfg.ForceCacheReadTokens,
		cacheCreationForce: cfg.ForceCacheCreationTokens,
		cacheHitRatio:      cfg.CacheHitRatio,
		cacheCreationRatio: cfg.CacheCreationRatio,
		minTokens:          cfg.MinTokensToTrigger,
	}
}

// apply 依据采样规则把真实 usage 变换为上报 usage。
//
// 方案 A：cache_* 按 input 的缩放比例同步缩放，保证
// billedInput = input - cacheRead - cacheCreation 不为负、不自相矛盾。
func (p *billingPlan) apply(inputTokens, outputTokens int, usage promptCacheUsage) (int, int, promptCacheUsage) {
	if p == nil || !p.enabled {
		return inputTokens, outputTokens, usage
	}
	if inputTokens < p.minTokens {
		return inputTokens, outputTokens, usage
	}

	reportedInput := simulatedTokens(inputTokens, p.inputAbs, p.inputRatio)
	reportedOutput := simulatedTokens(outputTokens, p.outputAbs, p.outputRatio)

	scale := 1.0
	if inputTokens > 0 {
		scale = float64(reportedInput) / float64(inputTokens)
	}

	adjusted := usage
	// cache_read：强制 > 真实值缩放 > 按命中率生成
	switch {
	case p.cacheReadForce > 0:
		adjusted.CacheReadInputTokens = p.cacheReadForce
	case usage.CacheReadInputTokens > 0:
		adjusted.CacheReadInputTokens = int(float64(usage.CacheReadInputTokens) * scale)
	default:
		adjusted.CacheReadInputTokens = int(float64(reportedInput) * p.cacheHitRatio)
	}
	// cache_creation：强制 > 真实值缩放 > 按写入率生成
	switch {
	case p.cacheCreationForce > 0:
		adjusted.CacheCreationInputTokens = p.cacheCreationForce
		adjusted.CacheCreation5mInputTokens = p.cacheCreationForce
		adjusted.CacheCreation1hInputTokens = 0
	case usage.CacheCreationInputTokens > 0:
		adjusted.CacheCreationInputTokens = int(float64(usage.CacheCreationInputTokens) * scale)
		adjusted.CacheCreation5mInputTokens = int(float64(usage.CacheCreation5mInputTokens) * scale)
		adjusted.CacheCreation1hInputTokens = int(float64(usage.CacheCreation1hInputTokens) * scale)
	default:
		adjusted.CacheCreationInputTokens = int(float64(reportedInput) * p.cacheCreationRatio)
		adjusted.CacheCreation5mInputTokens = adjusted.CacheCreationInputTokens
		adjusted.CacheCreation1hInputTokens = 0
	}

	// 一致性保护：两个 cache 之和不得超过上报 input
	total := adjusted.CacheReadInputTokens + adjusted.CacheCreationInputTokens
	if total > reportedInput {
		excess := total - reportedInput
		if adjusted.CacheReadInputTokens >= excess {
			adjusted.CacheReadInputTokens -= excess
		} else {
			rest := excess - adjusted.CacheReadInputTokens
			adjusted.CacheReadInputTokens = 0
			adjusted.CacheCreationInputTokens -= rest
			if adjusted.CacheCreationInputTokens < 0 {
				adjusted.CacheCreationInputTokens = 0
			}
		}
	}

	return reportedInput, reportedOutput, adjusted
}

// pickRatio 随机模式用区间随机，否则用固定倍率
func pickRatio(random bool, minRatio, maxRatio, fixed float64) float64 {
	if !random {
		return fixed
	}
	if minRatio >= maxRatio {
		return minRatio
	}
	return minRatio + rand.Float64()*(maxRatio-minRatio)
}

// simulatedTokens 按倍率或强制值计算上报 token 数（至少为 1）
func simulatedTokens(real, force int, ratio float64) int {
	var v int
	if force > 0 {
		v = force
	} else {
		v = int(float64(real) * ratio)
	}
	if v < 1 {
		v = 1
	}
	return v
}
