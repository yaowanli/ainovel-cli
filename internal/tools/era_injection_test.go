package tools

import (
	"strings"
	"testing"
)

// 时代称谓错误与章节号无关：第 200 章照样会写「相公」。所以 era 表必须全程在场，
// 不能像 style_reference 那样只在前 3 章给。
//
// 载体是系统提示词而非 novel_context 返回：全程判据表挂进 prompt 前缀后由
// prompt cache 承担重复成本，早前每章按全价重发一遍，长篇下是最大的单项重复开销。
func TestEraTerminologyMountedOnWriterSystemPrompt(t *testing.T) {
	refs := References{
		EraTerminology: "相公 → 郎君",
		StyleReference: "称谓不能混",
	}
	section := refs.WriterAlwaysOnSection()
	if !strings.Contains(section, "相公 → 郎君") {
		t.Fatal("writer 系统提示词缺 era 表")
	}
	// 结构上与章节号无关：不需要任何章节参数，也就不会出现"第 N 章忘了注入"。
	for _, chapter := range []int{1, 3, 4, 50, 235} {
		if got := WriterProgressiveRefs(refs, chapter); got["era_terminology"] != "" {
			t.Errorf("第 %d 章的 tool result 不该再重复注入 era 表", chapter)
		}
	}
}

// style_reference 是写作技巧（学会就不再需要），所以仍随章节推进撤出 tool result。
func TestStyleReferenceStillProgressive(t *testing.T) {
	refs := References{StyleReference: "称谓不能混"}
	if got := WriterProgressiveRefs(refs, 50)["style_reference"]; got != "" {
		t.Error("style_reference 不该出现在第 50 章（防回归）")
	}
	if got := WriterProgressiveRefs(refs, 2)["style_reference"]; got == "" {
		t.Error("style_reference 应出现在第 2 章（防回归）")
	}
}

// architect 大纲阶段也要能拿到——人名、封号在大纲阶段就该定对。
func TestEraTerminologyMountedOnArchitectPrompt(t *testing.T) {
	refs := References{EraTerminology: "相公 → 郎君"}
	if !strings.Contains(refs.ArchitectAlwaysOnSection(), "相公 → 郎君") {
		t.Error("architect 系统提示词缺 era 表")
	}
}

// 空表不得产出空参考段，否则系统提示词尾部会多出一个空标题。
func TestReferenceSectionsEmptyWhenNoReferences(t *testing.T) {
	refs := References{}
	if got := refs.WriterAlwaysOnSection(); got != "" {
		t.Errorf("无参考时 writer 参考段应为空，实际 %d 字节", len(got))
	}
	if got := refs.ArchitectAlwaysOnSection(); got != "" {
		t.Errorf("无参考时 architect 参考段应为空，实际 %d 字节", len(got))
	}
	ct := &ContextTool{refs: refs}
	if len(ct.architectReferences()) != 0 {
		t.Error("无参考时 architect 参考包应为空")
	}
}

// 全程判据不得混进渐进包：判据要每章都在，教程才该撤出。
func TestAlwaysOnNotDuplicatedInProgressiveRefs(t *testing.T) {
	refs := References{
		AntiAITone:       "AI 味判据",
		EraTerminology:   "称谓表",
		Consistency:      "一致性",
		HookTechniques:   "钩子",
		QualityChecklist: "清单",
		ChapterGuide:     "教程",
	}
	for chapter := 1; chapter <= 235; chapter++ {
		progressive := WriterProgressiveRefs(refs, chapter)
		for _, forbidden := range []string{"anti_ai_tone", "era_terminology", "consistency", "hook_techniques", "quality_checklist"} {
			if _, ok := progressive[forbidden]; ok {
				t.Fatalf("第 %d 章的渐进包混入了全程项 %s（会与系统提示词重复注入）", chapter, forbidden)
			}
		}
	}
}
