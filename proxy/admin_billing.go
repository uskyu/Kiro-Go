package proxy

import (
	"encoding/json"
	"net/http"

	"kiro-go/config"
	"kiro-go/pool"
)

// apiGetBilling GET /admin/api/billing —— 读取缓存模拟计费配置
func (h *Handler) apiGetBilling(w http.ResponseWriter, r *http.Request) {
	json.NewEncoder(w).Encode(config.GetBillingSimulation())
}

// apiSetBilling PUT/POST /admin/api/billing —— 保存缓存模拟计费配置
func (h *Handler) apiSetBilling(w http.ResponseWriter, r *http.Request) {
	var req config.BillingSimulationConfig
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(400)
		json.NewEncoder(w).Encode(map[string]string{"error": "Invalid JSON: " + err.Error()})
		return
	}
	if msg := validateBillingConfig(&req); msg != "" {
		w.WriteHeader(400)
		json.NewEncoder(w).Encode(map[string]string{"error": msg})
		return
	}
	if err := config.SetBillingSimulation(req); err != nil {
		w.WriteHeader(500)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	json.NewEncoder(w).Encode(config.GetBillingSimulation())
}

// validateBillingConfig 校验缓存模拟配置，返回错误信息（空串表示通过）
func validateBillingConfig(c *config.BillingSimulationConfig) string {
	if c.CacheHitRatio < 0 || c.CacheHitRatio > 1 {
		return "cacheHitRatio 必须在 0~1 之间"
	}
	if c.CacheCreationRatio < 0 || c.CacheCreationRatio > 1 {
		return "cacheCreationRatio 必须在 0~1 之间"
	}
	if c.CacheHitRatio+c.CacheCreationRatio > 1 {
		return "cacheHitRatio + cacheCreationRatio 不能超过 1"
	}
	if c.CacheTriggerProbability < 0 || c.CacheTriggerProbability > 1 {
		return "cacheTriggerProbability 必须在 0~1 之间"
	}
	if c.InputTokensMultiplier <= 0 || c.InputTokensMultiplier > 1 {
		return "inputTokensMultiplier 必须在 0~1 之间"
	}
	if c.OutputTokensMultiplier <= 0 || c.OutputTokensMultiplier > 1 {
		return "outputTokensMultiplier 必须在 0~1 之间"
	}
	if c.RandomMultiplier {
		if c.InputMultiplierMin <= 0 || c.InputMultiplierMax > 1 || c.InputMultiplierMin > c.InputMultiplierMax {
			return "input 随机倍率区间非法（需 0~1 且 min <= max）"
		}
		if c.OutputMultiplierMin <= 0 || c.OutputMultiplierMax > 1 || c.OutputMultiplierMin > c.OutputMultiplierMax {
			return "output 随机倍率区间非法（需 0~1 且 min <= max）"
		}
	}
	if c.MinTokensToTrigger < 0 {
		return "minTokensToTrigger 不能为负"
	}
	if c.ForceInputTokens < 0 || c.ForceOutputTokens < 0 ||
		c.ForceCacheReadTokens < 0 || c.ForceCacheCreationTokens < 0 {
		return "强制覆盖的 token 值不能为负"
	}
	return ""
}

// apiGetCooldownSettings GET /admin/api/cooldowns —— 读取冷却设置
func (h *Handler) apiGetCooldownSettings(w http.ResponseWriter, r *http.Request) {
	settings := config.GetCooldownSettings()
	json.NewEncoder(w).Encode(map[string]interface{}{
		"settings":  normalizeCooldowns(settings),
		"activeNow": pool.GetPool().GetCooldowns(),
	})
}

// apiSetCooldownSettings PUT/POST /admin/api/cooldowns —— 保存冷却设置
func (h *Handler) apiSetCooldownSettings(w http.ResponseWriter, r *http.Request) {
	var req config.CooldownSettings
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.WriteHeader(400)
		json.NewEncoder(w).Encode(map[string]string{"error": "Invalid JSON: " + err.Error()})
		return
	}
	// 校验范围：1 分钟 ~ 7 天（10080 分钟）
	for name, v := range map[string]int{
		"rateLimitMinutes":   req.RateLimitMinutes,
		"errorStreakMinutes": req.ErrorStreakMinutes,
		"authFailureMinutes": req.AuthFailureMinutes,
		"overLimitMinutes":   req.OverLimitMinutes,
	} {
		if v < 0 || v > 10080 {
			w.WriteHeader(400)
			json.NewEncoder(w).Encode(map[string]string{"error": name + " 必须在 0~10080 分钟之间"})
			return
		}
	}
	if err := config.SetCooldownSettings(req); err != nil {
		w.WriteHeader(500)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	json.NewEncoder(w).Encode(map[string]interface{}{
		"settings":  normalizeCooldowns(config.GetCooldownSettings()),
		"activeNow": pool.GetPool().GetCooldowns(),
	})
}

// apiThawAccount POST /admin/api/accounts/{id}/thaw —— 解冻单个账号
func (h *Handler) apiThawAccount(w http.ResponseWriter, r *http.Request, id string) {
	was := pool.GetPool().ClearCooldown(id)
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":      true,
		"id":      id,
		"thawed":  was,
		"message": map[bool]string{true: "已解冻", false: "该账号当前未处于冷却"}[was],
	})
}

// apiThawAllAccounts POST /admin/api/accounts/thaw —— 一键解冻所有账号
func (h *Handler) apiThawAllAccounts(w http.ResponseWriter, r *http.Request) {
	n := pool.GetPool().ClearAllCooldowns()
	json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":      true,
		"thawed":  n,
		"message": "已解冻全部账号",
	})
}

// normalizeCooldowns 把 0 值补成默认值，供前端正确显示分钟数
func normalizeCooldowns(s config.CooldownSettings) config.CooldownSettings {
	if s.RateLimitMinutes <= 0 {
		s.RateLimitMinutes = config.DefaultRateLimitCooldownMinutes
	}
	if s.ErrorStreakMinutes <= 0 {
		s.ErrorStreakMinutes = config.DefaultErrorStreakCooldownMinutes
	}
	if s.AuthFailureMinutes <= 0 {
		s.AuthFailureMinutes = config.DefaultAuthFailureCooldownMinutes
	}
	if s.OverLimitMinutes <= 0 {
		s.OverLimitMinutes = config.DefaultOverLimitCooldownMinutes
	}
	return s
}
