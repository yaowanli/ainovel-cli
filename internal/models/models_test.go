package models

import "testing"

// 模型标识匹配直接决定价格与上下文窗口取自哪一条记录。
// 匹配放宽过头会把价格算到便宜的旧型号上，放窄过头会让用户必须写全日期串。
func TestModelLookupMatches(t *testing.T) {
	cases := []struct {
		known, target string
		want          bool
	}{
		{"claude-sonnet-4", "claude-sonnet-4", true},
		{"claude-sonnet-4-20250514", "claude-sonnet-4", true},
		{"claude-sonnet-4", "claude-sonnet-4-20250514", true},
		// 日期后缀必须是连字符 + 恰好 8 位数字。
		{"claude-sonnet-4", "claude-sonnet-4-2025051", false},
		{"claude-sonnet-4", "claude-sonnet-4-202505140", false},
		{"claude-sonnet-4", "claude-sonnet-4-2025051a", false},
		{"claude-sonnet-4", "claude-sonnet-4-beta", false},
		{"claude-sonnet-4", "claude-sonnet-45", false},
		{"claude-sonnet-4", "claude-sonnet-3", false},
	}
	for _, c := range cases {
		if got := modelLookupMatches(c.known, c.target); got != c.want {
			t.Errorf("modelLookupMatches(%q, %q) = %v, want %v", c.known, c.target, got, c.want)
		}
	}
}

// "." 与 "-" 在各家模型 ID 里互为变体，归一后才能匹配上。
func TestNormalizeModelLookupID(t *testing.T) {
	cases := map[string]string{
		"  Claude-Sonnet-4  ": "claude-sonnet-4",
		"claude.sonnet.4":     "claude-sonnet-4",
		"GEMINI-2.5-PRO":      "gemini-2-5-pro",
	}
	for in, want := range cases {
		if got := normalizeModelLookupID(in); got != want {
			t.Errorf("normalizeModelLookupID(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsDatedModelSuffix(t *testing.T) {
	cases := map[string]bool{
		"-20250514":  true,
		"-00000000":  true,
		"20250514":   false,
		"-2025051":   false,
		"-202505144": false,
		"-2025051x":  false,
		"":           false,
	}
	for in, want := range cases {
		if got := isDatedModelSuffix(in); got != want {
			t.Errorf("isDatedModelSuffix(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestHasDatedSuffix(t *testing.T) {
	if !hasDatedSuffix("claude-sonnet-4-20250514") {
		t.Error("claude-sonnet-4-20250514 应被识别为带日期后缀")
	}
	if hasDatedSuffix("claude-sonnet-4") {
		t.Error("claude-sonnet-4 不应被识别为带日期后缀")
	}
}

// lookupModelEntry 必须遵守 provider 过滤：同名模型在不同厂商下价格不同，
// 串台会直接把成本算错。
func TestLookupModelEntryFiltersByProvider(t *testing.T) {
	entries := []ModelEntry{
		{Provider: "anthropic", ID: "claude-sonnet-4", InputCostPer1M: 3},
		{Provider: "openrouter", ID: "claude-sonnet-4", InputCostPer1M: 3.5},
	}
	got, ok := lookupModelEntry(entries, "Anthropic", "claude-sonnet-4")
	if !ok || got.Provider != "anthropic" {
		t.Errorf("provider 大小写不敏感匹配失败：%+v ok=%v", got, ok)
	}
	got, ok = lookupModelEntry(entries, "OPENROUTER", "claude-sonnet-4")
	if !ok || got.InputCostPer1M != 3.5 {
		t.Errorf("应命中 openrouter 条目：%+v ok=%v", got, ok)
	}
	if _, ok := lookupModelEntry(entries, "unknown", "claude-sonnet-4"); ok {
		t.Error("未知 provider 不应命中")
	}
}

// provider 为空时按"不筛选"语义查找。
func TestLookupModelEntryEmptyProviderMatchesAny(t *testing.T) {
	entries := []ModelEntry{{Provider: "anthropic", ID: "claude-sonnet-4"}}
	if _, ok := lookupModelEntry(entries, "", "claude-sonnet-4"); !ok {
		t.Error("空 provider 应视为不筛选")
	}
}

func TestCleanModelName(t *testing.T) {
	cases := map[string]string{
		"Claude 3.5 Sonnet: Anthropic": "Anthropic",
		"GPT-4o":                       "GPT-4o",
		"a: b: c":                      "b: c",
		"":                             "",
	}
	for in, want := range cases {
		if got := cleanModelName(in); got != want {
			t.Errorf("cleanModelName(%q) = %q, want %q", in, got, want)
		}
	}
}

// tokenToMillion 处理 OpenRouter 的"每 token 价格"字符串。
// 脏数据（空、非法、负数）必须归零而不是让成本变成负数或 NaN。
func TestTokenToMillion(t *testing.T) {
	cases := map[string]float64{
		"":          0,
		"abc":       0,
		"-1":        0,
		"0":         0,
		"0.0000015": 1.5,
		"0.000003":  3,
	}
	for in, want := range cases {
		if got := tokenToMillion(in); got != want {
			t.Errorf("tokenToMillion(%q) = %v, want %v", in, got, want)
		}
	}
}

// 编译期基线必须自洽：非零价格不能配零窗口，否则预算估算会给出荒谬的单价。
func TestGeneratedBaselineIsSelfConsistent(t *testing.T) {
	r := NewModelRegistry()
	if len(r.models) == 0 {
		t.Fatal("编译期模型基线为空")
	}
	seen := make(map[string]bool, len(r.models))
	for _, m := range r.models {
		key := m.Provider + "/" + m.ID
		if seen[key] {
			t.Errorf("模型基线存在重复条目：%s", key)
		}
		seen[key] = true
		if m.ID == "" || m.Provider == "" {
			t.Errorf("模型条目缺少 provider/id：%+v", m)
		}
		if m.InputCostPer1M < 0 || m.OutputCostPer1M < 0 {
			t.Errorf("模型价格不能为负：%+v", m)
		}
		if m.InputCostPer1M > 0 && m.ContextWindow <= 0 {
			t.Errorf("有定价但缺上下文窗口：%+v", m)
		}
	}
}
