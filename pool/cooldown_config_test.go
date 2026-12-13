package pool

import (
	"path/filepath"
	"testing"
	"time"

	"kiro-go/config"
)

// TestCooldownUsesConfiguredMinutes 验证冷却时长确实取自后台配置（分钟数），
// 而不是硬编码的 1 小时/1 分钟。
func TestCooldownUsesConfiguredMinutes(t *testing.T) {
	// 初始化临时配置，才能持久化冷却设置
	cfgFile := filepath.Join(t.TempDir(), "config.json")
	if err := config.Init(cfgFile); err != nil {
		t.Fatalf("config.Init: %v", err)
	}

	// 配置成 3 分钟
	if err := config.SetCooldownSettings(config.CooldownSettings{
		RateLimitMinutes:   3,
		ErrorStreakMinutes: 2,
		AuthFailureMinutes: 1440,
		OverLimitMinutes:   5,
	}); err != nil {
		t.Fatalf("set cooldown settings: %v", err)
	}

	p := &AccountPool{
		cooldowns:   make(map[string]time.Time),
		errorCounts: make(map[string]int),
	}

	// 429/配额错误 → 应冷却约 3 分钟
	p.RecordError("acct-a", true)
	until := p.cooldowns["acct-a"]
	remain := time.Until(until)
	if remain < 2*time.Minute+50*time.Second || remain > 3*time.Minute+10*time.Second {
		t.Fatalf("429 冷却应约 3 分钟，实际 %v", remain)
	}

	// 连续 3 次普通错误 → 应冷却约 2 分钟
	for i := 0; i < 3; i++ {
		p.RecordError("acct-b", false)
	}
	remain = time.Until(p.cooldowns["acct-b"])
	if remain < 1*time.Minute+50*time.Second || remain > 2*time.Minute+10*time.Second {
		t.Fatalf("连续错误冷却应约 2 分钟，实际 %v", remain)
	}
}

// TestClearCooldown 验证解冻会清除冷却并重置错误计数。
func TestClearCooldown(t *testing.T) {
	p := &AccountPool{
		cooldowns:   make(map[string]time.Time),
		errorCounts: make(map[string]int),
	}
	p.cooldowns["acct-x"] = time.Now().Add(time.Hour)
	p.errorCounts["acct-x"] = 5

	if !p.ClearCooldown("acct-x") {
		t.Fatal("应报告该账号原本处于冷却")
	}
	if _, ok := p.cooldowns["acct-x"]; ok {
		t.Fatal("冷却应已被清除")
	}
	if p.errorCounts["acct-x"] != 0 {
		t.Fatal("错误计数应被重置")
	}
	// 再次解冻应返回 false
	if p.ClearCooldown("acct-x") {
		t.Fatal("已解冻的账号再次解冻应返回 false")
	}
}

// TestClearAllCooldowns 验证一键解冻清除全部冷却。
func TestClearAllCooldowns(t *testing.T) {
	p := &AccountPool{
		cooldowns: map[string]time.Time{
			"a": time.Now().Add(time.Hour),
			"b": time.Now().Add(time.Minute),
		},
		errorCounts: map[string]int{"a": 3, "b": 1},
	}
	n := p.ClearAllCooldowns()
	if n != 2 {
		t.Fatalf("应解冻 2 个，实际 %d", n)
	}
	if len(p.cooldowns) != 0 {
		t.Fatal("应无剩余冷却")
	}
	if len(p.errorCounts) != 0 {
		t.Fatal("应无剩余错误计数")
	}
}

// TestGetCooldownsReportsRemaining 验证冷却查询返回剩余秒数。
func TestGetCooldownsReportsRemaining(t *testing.T) {
	p := &AccountPool{
		cooldowns:   map[string]time.Time{"c": time.Now().Add(90 * time.Second)},
		errorCounts: map[string]int{"c": 3},
	}
	list := p.GetCooldowns()
	if len(list) != 1 || list[0].ID != "c" {
		t.Fatalf("应返回 1 条冷却记录，实际 %+v", list)
	}
	if list[0].RemainingSec < 80 || list[0].RemainingSec > 90 {
		t.Fatalf("剩余秒数应约 90，实际 %d", list[0].RemainingSec)
	}
	if list[0].ErrorCount != 3 {
		t.Fatalf("错误计数应为 3，实际 %d", list[0].ErrorCount)
	}
}
