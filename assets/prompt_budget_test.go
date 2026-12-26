package assets

import (
	"strings"
	"testing"
)

// 成本回归基线。
//
// 三条结构性事实必须长期成立，否则长篇的每章固定开销会悄悄涨回去：
//
//  1. 全程静态参考在 system prompt 里（可命中 prompt cache，按缓存价计费）；
//  2. 全程参考不随章节号重复出现在每次调用的 user 消息里；
//  3. 渐进式参考没有混进全程层（否则本该在第 3 章后撤出的写作教程被永久绑定）。
//
// 这里断言"哪一层装了什么"和总体积上限，不断言全文快照：
// writer.md 与各参考都是活文件，锁全文会让每次有意的协议变更都要刷新快照，
// 久而久之就变成自证。

// budget 是每角色的 system prompt rune 上限。
//
// 数字来自本轮优化后的实测值上浮约 30%。真正的回归（把参考资料搬回
// tool result、或把渐进参考误升为全程）会让体积翻倍以上，这个上限能挡住。
var promptSizeBudget = map[string]int{
	"writer":          24000,
	"architect":       26000,
	"architect_short": 26000,
	"editor":          26000,
}

func buildAllPrompts(t *testing.T, style string) map[string]string {
	t.Helper()
	b := Load(style, LoadOptions{}) // 零值 opts：只用内置内容，结果确定
	return map[string]string{
		"writer":          BuildWriterAgentPrompt(b, style),
		"architect":       BuildArchitectPrompt(b.Prompts.ArchitectLong, b.References),
		"architect_short": BuildArchitectShortPrompt(b.Prompts.ArchitectShort, b.References),
		"editor":          BuildEditorPrompt(b.Prompts.Editor, b.References),
	}
}

// 参考内容都很长，取一段稳定前缀做"内容是否在场"的探针，避免整段比较。
func probe(body string) string {
	body = strings.TrimSpace(body)
	r := []rune(body)
	if len(r) > 120 {
		return string(r[:120])
	}
	return body
}

func TestAlwaysOnReferencesReachSystemPrompt(t *testing.T) {
	// 用真实题材：弧型模板按 style 加载，style="" 时本就为空。
	b := Load("wuxia", LoadOptions{})
	refs := b.References

	checks := []struct {
		role   string
		prompt string
		body   string
		name   string
	}{
		{"writer", BuildWriterAgentPrompt(b, ""), refs.AntiAITone, "去 AI 味判据"},
		{"writer", BuildWriterAgentPrompt(b, ""), refs.Consistency, "一致性检查"},
		{"writer", BuildWriterAgentPrompt(b, ""), refs.HookTechniques, "钩子技法"},
		{"writer", BuildWriterAgentPrompt(b, ""), refs.QualityChecklist, "质量清单"},
		{"architect", BuildArchitectPrompt(b.Prompts.ArchitectLong, refs), refs.OutlineTemplate, "规划模板"},
		{"architect", BuildArchitectPrompt(b.Prompts.ArchitectLong, refs), refs.CharacterTemplate, "角色模板"},
		{"architect", BuildArchitectPrompt(b.Prompts.ArchitectLong, refs), refs.LongformPlanning, "长篇规划"},
		{"architect", BuildArchitectPrompt(b.Prompts.ArchitectLong, refs), refs.Differentiation, "差异化"},
		{"architect", BuildArchitectPrompt(b.Prompts.ArchitectLong, refs), refs.ArcTemplates, "弧型模板"},
		{"editor", BuildEditorPrompt(b.Prompts.Editor, refs), refs.AntiAITone, "去 AI 味判据"},
	}
	for _, c := range checks {
		if strings.TrimSpace(c.body) == "" {
			t.Errorf("%s 的 %s 参考为空，无法校验", c.role, c.name)
			continue
		}
		if !strings.Contains(c.prompt, probe(c.body)) {
			t.Errorf("%s 的 system prompt 缺少 %s 参考", c.role, c.name)
		}
	}
}

// 时代称谓表只对内置了它的题材（history）存在；存在时必须进 writer 的全程层。
func TestEraTerminologyMountedWhenPresent(t *testing.T) {
	b := Load("history", LoadOptions{})
	term := strings.TrimSpace(b.References.EraTerminology)
	if term == "" {
		t.Skip("history 题材未内置时代称谓表")
	}
	if !strings.Contains(BuildWriterAgentPrompt(b, "history"), probe(term)) {
		t.Error("writer system prompt 缺少时代称谓对照表")
	}
}

// 渐进参考不得出现在全程层：写作教程学会即可撤出，前 3 章之后还挂着是纯浪费。
func TestProgressiveReferencesStayOutOfAlwaysOnLayer(t *testing.T) {
	b := Load("", LoadOptions{})
	refs := b.References
	prompts := buildAllPrompts(t, "")

	progressive := map[string]string{
		"chapter_guide":     refs.ChapterGuide,
		"dialogue_writing":  refs.DialogueWriting,
		"style_reference":   refs.StyleReference,
		"chapter_template":  refs.ChapterTemplate,
		"content_expansion": refs.ContentExpansion,
	}
	for name, body := range progressive {
		if strings.TrimSpace(body) == "" {
			continue
		}
		p := probe(body)
		for role, prompt := range prompts {
			if strings.Contains(prompt, p) {
				t.Errorf("%s 的全程层混入了渐进参考 %s", role, name)
			}
		}
	}
}

// 体积上限：挡住"参考资料回流 tool result"与"渐进参考误升全程"两类回归。
func TestSystemPromptStaysWithinBudget(t *testing.T) {
	for style, prompts := range map[string]map[string]string{
		"":      buildAllPrompts(t, ""),
		"wuxia": buildAllPrompts(t, "wuxia"),
	} {
		for role, prompt := range prompts {
			n := len([]rune(prompt))
			budget, ok := promptSizeBudget[role]
			if !ok {
				t.Fatalf("角色 %s 未登记体积预算", role)
			}
			if n > budget {
				t.Errorf("style=%q %s system prompt %d runes，超过预算 %d",
					style, role, n, budget)
			}
			t.Logf("style=%q %-9s %6d runes (预算 %d)", style, role, n, budget)
		}
	}
}

// 同一本书内 writer 的 system prompt 必须逐字节稳定——prompt cache 靠前缀命中，
// 内容一变整条缓存前缀就失效，成本从"几乎免费"跳回全价。
func TestWriterPromptIsStableAcrossBuilds(t *testing.T) {
	first := BuildWriterAgentPrompt(Load("", LoadOptions{}), "")
	for i := 0; i < 5; i++ {
		if got := BuildWriterAgentPrompt(Load("", LoadOptions{}), ""); got != first {
			t.Fatal("writer system prompt 不是确定性产物，prompt cache 前缀会失效")
		}
	}
}

// 不同 style 之间 prompt 必须不同，否则 style 覆盖根本没生效。
func TestStyleAffectsWriterPrompt(t *testing.T) {
	a := BuildWriterAgentPrompt(Load("", LoadOptions{}), "玄幻")
	b := BuildWriterAgentPrompt(Load("", LoadOptions{}), "都市")
	if a == b {
		t.Fatal("style 未影响 writer system prompt")
	}
}
