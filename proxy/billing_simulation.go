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
	// downgrade1hTo5m 把 1h 缓存创建并入 5m（1h 单价更贵）
	downgrade1hTo5m bool
	// useUpstreamCache 为 false 时忽略真实缓存分布，按比例强制生成
	useUpstreamCache bool
}

// sampleBillingPlan 依据当前配置采样一次计费方案（未启用时返回 nil）
func sampleBillingPlan() *billingPlan {
	cfg := config.GetBillingSimulation()
	if !cfg.Enabled {
		return nil
	}
	// 概率触发：未命中则本请求原样上报
	// 未配置（0）视为「总是触发」，否则用户开了开关却永不生效
	prob := cfg.CacheTriggerProbability
	if prob <= 0 || prob > 1.0 {
		prob = 1.0
	}
	if prob < 1.0 && rand.Float64() > prob {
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
		// 未配置时默认降级（省钱）
		downgrade1hTo5m:  cfg.Downgrade1hTo5m == nil || *cfg.Downgrade1hTo5m,
		useUpstreamCache: cfg.UseUpstreamCache == nil || *cfg.UseUpstreamCache,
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
	if !p.useUpstreamCache {
		// 忽略真实分布，完全按配置比例生成（用于强制压低单价）。
		// 注意 read 与 creation 必须一起决定，只改一个会被另一段 switch 覆盖。
		adjusted = promptCacheUsage{}
		if p.cacheReadForce > 0 {
			adjusted.CacheReadInputTokens = p.cacheReadForce
		} else {
			adjusted.CacheReadInputTokens = int(float64(reportedInput) * p.cacheHitRatio)
		}
		if p.cacheCreationForce > 0 {
			adjusted.CacheCreationInputTokens = p.cacheCreationForce
		} else {
			adjusted.CacheCreationInputTokens = int(float64(reportedInput) * p.cacheCreationRatio)
		}
		if adjusted.CacheCreationInputTokens > 0 {
			adjusted.CacheCreation5mInputTokens = adjusted.CacheCreationInputTokens
		}
	} else {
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
	}

	// 一致性保护：两个 cache 之和不得超过上报 input。
	// 按同一比例整体缩减，并同步缩减 5m/1h 明细，否则会出现
	// cache_creation_input_tokens=479 而 ephemeral_5m=564 这种自相矛盾。
	total := adjusted.CacheReadInputTokens + adjusted.CacheCreationInputTokens
	if total > reportedInput && total > 0 {
		ratio := float64(reportedInput) / float64(total)
		adjusted.CacheReadInputTokens = int(float64(adjusted.CacheReadInputTokens) * ratio)
		adjusted.CacheCreationInputTokens = int(float64(adjusted.CacheCreationInputTokens) * ratio)
		adjusted.CacheCreation5mInputTokens = int(float64(adjusted.CacheCreation5mInputTokens) * ratio)
		adjusted.CacheCreation1hInputTokens = int(float64(adjusted.CacheCreation1hInputTokens) * ratio)
		// 舍入误差可能导致明细之和略超总数，再兜一次
		detail := adjusted.CacheCreation5mInputTokens + adjusted.CacheCreation1hInputTokens
		if detail > adjusted.CacheCreationInputTokens {
			adjusted.CacheCreation5mInputTokens = adjusted.CacheCreationInputTokens
			adjusted.CacheCreation1hInputTokens = 0
		}
	}

	// 明细与总数必须一致。
	//
	// 原版 Compute 里 creation 被 85% 上限截断，但 computePromptCacheTTLBreakdown
	// 用的是 100% 的 TotalInputTokens 作基数，会出现 5m+1h > creation 的矛盾。
	// 这里按比例把明细缩到 creation 总数，保证下游计费可复算。
	detail := adjusted.CacheCreation5mInputTokens + adjusted.CacheCreation1hInputTokens
	if detail > adjusted.CacheCreationInputTokens && detail > 0 {
		ratio := float64(adjusted.CacheCreationInputTokens) / float64(detail)
		m5 := int(float64(adjusted.CacheCreation5mInputTokens) * ratio)
		if m5 > adjusted.CacheCreationInputTokens {
			m5 = adjusted.CacheCreationInputTokens
		}
		adjusted.CacheCreation5mInputTokens = m5
		adjusted.CacheCreation1hInputTokens = adjusted.CacheCreationInputTokens - m5
		if adjusted.CacheCreation1hInputTokens < 0 {
			adjusted.CacheCreation1hInputTokens = 0
		}
	}

	// 1h 缓存单价（通常 ¥30.4/M）比 5m（¥19/M）贵约 60%，
	// 而这里的缓存本来就是虚拟出来的，没有真实 TTL 差异。
	// 默认把 1h 全部并入 5m，直接降低下游计费。
	if p.downgrade1hTo5m && adjusted.CacheCreation1hInputTokens > 0 {
		adjusted.CacheCreation5mInputTokens += adjusted.CacheCreation1hInputTokens
		adjusted.CacheCreation1hInputTokens = 0
	}

	return reportedInput, reportedOutput, adjusted
}

// pickRatio 随机模式用区间随机，否则用固定倍率。
//
// 关键兜底：倍率未配置（0 或超出 (0,1]）时按 1.0 处理，即「不打折」。
// 否则零值会把所有请求的 token 压成 1，属于灾难性误配。
func pickRatio(random bool, minRatio, maxRatio, fixed float64) float64 {
	if !random {
		if fixed <= 0 || fixed > 1.0 {
			return 1.0
		}
		return fixed
	}
	lo := minRatio
	if lo <= 0 || lo > 1.0 {
		lo = 1.0
	}
	hi := maxRatio
	if hi <= 0 || hi > 1.0 {
		hi = 1.0
	}
	if lo >= hi {
		return lo
	}
	return lo + rand.Float64()*(hi-lo)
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
