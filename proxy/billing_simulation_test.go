package proxy

import "testing"

// TestZeroMultiplierMeansNoDiscount 验证倍率未配置（0）时不做打折，
// 而不是把所有 token 压成 1（灾难性误配）。
func TestZeroMultiplierMeansNoDiscount(t *testing.T) {
	plan := &billingPlan{
		enabled:            true,
		inputRatio:         pickRatio(false, 0.05, 1.0, 0),
		outputRatio:        pickRatio(false, 0.05, 1.0, 0),
		cacheHitRatio:      0,
		cacheCreationRatio: 0,
		minTokens:          0,
	}
	in, out, _ := plan.apply(10000, 500, promptCacheUsage{})
	if in != 10000 || out != 500 {
		t.Fatalf("倍率为 0 应视为不打折，实际 in=%d out=%d", in, out)
	}
}

// TestConfiguredMultiplierApplies 验证配置的倍率确实生效。
func TestConfiguredMultiplierApplies(t *testing.T) {
	plan := &billingPlan{
		enabled:            true,
		inputRatio:         pickRatio(false, 0.05, 1.0, 0.1),
		outputRatio:        pickRatio(false, 0.05, 1.0, 0.23),
		cacheHitRatio:      0,
		cacheCreationRatio: 0,
		minTokens:          0,
	}
	in, out, _ := plan.apply(10000, 1000, promptCacheUsage{})
	if in != 1000 {
		t.Fatalf("input 应为 10000*0.1=1000，实际 %d", in)
	}
	if out != 230 {
		t.Fatalf("output 应为 1000*0.23=230，实际 %d", out)
	}
}

// TestCacheFieldsScaleWithInput 验证方案 A：cache_* 跟随 input 缩放。
func TestCacheFieldsScaleWithInput(t *testing.T) {
	usage := promptCacheUsage{
		CacheReadInputTokens:       4000,
		CacheCreationInputTokens:   1000,
		CacheCreation5mInputTokens: 1000,
	}
	plan := &billingPlan{enabled: true, inputRatio: 0.1, outputRatio: 1.0, minTokens: 0, useUpstreamCache: true}
	_, _, adj := plan.apply(10000, 100, usage)
	// input 缩放 0.1 倍 → cache_read 4000*0.1=400, creation 1000*0.1=100
	if adj.CacheReadInputTokens != 400 {
		t.Fatalf("cache_read 应缩放为 400，实际 %d", adj.CacheReadInputTokens)
	}
	if adj.CacheCreationInputTokens != 100 {
		t.Fatalf("cache_creation 应缩放为 100，实际 %d", adj.CacheCreationInputTokens)
	}
}

// TestCacheSumNeverExceedsInput 验证一致性保护：两个 cache 之和不超过上报 input。
func TestCacheSumNeverExceedsInput(t *testing.T) {
	usage := promptCacheUsage{CacheReadInputTokens: 9000, CacheCreationInputTokens: 5000}
	plan := &billingPlan{enabled: true, inputRatio: 0.1, outputRatio: 1.0, minTokens: 0, useUpstreamCache: true}
	in, _, adj := plan.apply(10000, 10, usage)
	sum := adj.CacheReadInputTokens + adj.CacheCreationInputTokens
	if sum > in {
		t.Fatalf("cache 之和 %d 不应超过上报 input %d", sum, in)
	}
}

// TestForceOverridesWhenSet 验证强制覆盖优先于倍率。
func TestForceOverridesWhenSet(t *testing.T) {
	plan := &billingPlan{
		enabled:     true,
		inputRatio:  0.1,
		outputRatio: 0.1,
		inputAbs:    5000,
		outputAbs:   800,
		minTokens:   0,
	}
	in, out, _ := plan.apply(100000, 10000, promptCacheUsage{})
	if in != 5000 || out != 800 {
		t.Fatalf("强制覆盖应生效，实际 in=%d out=%d", in, out)
	}
}

// TestDisabledPlanPassthrough 验证未启用时原样透传。
func TestDisabledPlanPassthrough(t *testing.T) {
	usage := promptCacheUsage{CacheReadInputTokens: 100, CacheCreationInputTokens: 50}
	in, out, adj := (*billingPlan)(nil).apply(1000, 200, usage)
	if in != 1000 || out != 200 {
		t.Fatalf("未启用应透传，实际 in=%d out=%d", in, out)
	}
	if adj != usage {
		t.Fatal("未启用时 cache usage 不应改动")
	}
}

// TestCacheCreationDetailConsistent 验证一致性保护后，
// cache_creation_input_tokens 与 5m/1h 明细之和保持一致（不出现明细大于总数）。
func TestCacheCreationDetailConsistent(t *testing.T) {
	usage := promptCacheUsage{
		CacheReadInputTokens:       2000,
		CacheCreationInputTokens:   1000,
		CacheCreation5mInputTokens: 1000,
	}
	// 上报 input 只有 1500，强制触发一致性保护
	plan := &billingPlan{enabled: true, inputRatio: 0.15, outputRatio: 1.0, minTokens: 0, useUpstreamCache: true}
	in, _, adj := plan.apply(10000, 10, usage)

	if adj.CacheReadInputTokens+adj.CacheCreationInputTokens > in {
		t.Fatalf("cache 之和应 <= 上报 input %d，实际 %d", in,
			adj.CacheReadInputTokens+adj.CacheCreationInputTokens)
	}
	detailSum := adj.CacheCreation5mInputTokens + adj.CacheCreation1hInputTokens
	if detailSum > adj.CacheCreationInputTokens {
		t.Fatalf("5m+1h 明细之和 %d 不应超过 cache_creation 总数 %d",
			detailSum, adj.CacheCreationInputTokens)
	}
}

// TestDetailNormalizedWhenExceedsCreation 验证明细超过总数时按比例归一化。
// 生产曾出现 cache_creation=3241 而 ephemeral_1h=3813 的矛盾。
func TestDetailNormalizedWhenExceedsCreation(t *testing.T) {
	usage := promptCacheUsage{
		CacheCreationInputTokens:   3241,
		CacheCreation1hInputTokens: 3813, // 大于总数
	}
	plan := &billingPlan{enabled: true, inputRatio: 1.0, outputRatio: 1.0, minTokens: 0, useUpstreamCache: true}
	_, _, adj := plan.apply(20000, 10, usage)

	if adj.CacheCreation5mInputTokens+adj.CacheCreation1hInputTokens > adj.CacheCreationInputTokens {
		t.Fatalf("明细之和 %d 不应超过 creation 总数 %d",
			adj.CacheCreation5mInputTokens+adj.CacheCreation1hInputTokens,
			adj.CacheCreationInputTokens)
	}
}

// TestDowngrade1hTo5m 验证 1h 缓存创建被并入 5m（1h 单价更贵）。
func TestDowngrade1hTo5m(t *testing.T) {
	usage := promptCacheUsage{
		CacheCreationInputTokens:   1000,
		CacheCreation1hInputTokens: 1000,
	}
	on := true
	plan := &billingPlan{enabled: true, inputRatio: 1.0, outputRatio: 1.0, minTokens: 0,
		downgrade1hTo5m: true, useUpstreamCache: true}
	_, _, adj := plan.apply(50000, 10, usage)
	if adj.CacheCreation1hInputTokens != 0 {
		t.Fatalf("开启降级时 1h 应为 0，实际 %d", adj.CacheCreation1hInputTokens)
	}
	if adj.CacheCreation5mInputTokens != 1000 {
		t.Fatalf("1h 应并入 5m，5m 应为 1000，实际 %d", adj.CacheCreation5mInputTokens)
	}
	_ = on
}

// TestUseUpstreamCacheFalseForcesProportion 验证关闭上游缓存分布时，
// cache 完全按 cacheHitRatio/cacheCreationRatio 生成，忽略真实值。
func TestUseUpstreamCacheFalseForcesProportion(t *testing.T) {
	usage := promptCacheUsage{
		CacheCreationInputTokens:   746227,
		CacheCreation1hInputTokens: 693435,
		CacheReadInputTokens:       1622,
	}
	plan := &billingPlan{
		enabled:            true,
		inputRatio:         0.2,
		outputRatio:        0.23,
		cacheHitRatio:      1.0,
		cacheCreationRatio: 0,
		minTokens:          0,
		useUpstreamCache:   false,
	}
	in, _, adj := plan.apply(1000000, 1146, usage)

	// reportedInput = 200000；cacheHitRatio=1 → read = 200000；creation = 0
	if adj.CacheReadInputTokens != in {
		t.Fatalf("应 100%% 标为缓存读：read=%d input=%d", adj.CacheReadInputTokens, in)
	}
	if adj.CacheCreationInputTokens != 0 {
		t.Fatalf("creationRatio=0 时 creation 应为 0，实际 %d", adj.CacheCreationInputTokens)
	}
}

// TestUseUpstreamCacheTrueKeepsReal 验证默认行为仍采用真实缓存分布。
func TestUseUpstreamCacheTrueKeepsReal(t *testing.T) {
	usage := promptCacheUsage{CacheReadInputTokens: 1000, CacheCreationInputTokens: 500}
	plan := &billingPlan{
		enabled: true, inputRatio: 1.0, outputRatio: 1.0, minTokens: 0,
		useUpstreamCache: true,
	}
	_, _, adj := plan.apply(10000, 10, usage)
	if adj.CacheReadInputTokens != 1000 || adj.CacheCreationInputTokens != 500 {
		t.Fatalf("应保留真实值，实际 read=%d create=%d",
			adj.CacheReadInputTokens, adj.CacheCreationInputTokens)
	}
}
