package tools

import (
	"encoding/json"
	"strings"
	"testing"
)

// 每章固定开销回归基线（对应 P0-2：静态参考从 tool result 迁进 system prompt）。
//
// 这条不变量是被 P0-2 亲手建立的：全程参考改由系统提示词承载、由 prompt cache
// 付重复成本；若它们再回到 novel_context 的返回里，就会变成"每章按全价重发一遍
// 同一份静态资料"，长篇下是单笔最大的浪费。
//
// 所以这里反过来钉：novel_context 的返回里**不允许**出现全程参考正文。

// costRefs 是一份"每条都足够长、能被稳定探测"的参考集。
func costRefs() References {
	body := func(s string) string { return strings.Repeat(s, 40) }
	return References{
		AntiAITone:       body("ANTIAI-TONE-PROBE"),
		EraTerminology:   body("ERA-TERMINOLOGY-PROBE"),
		Consistency:      body("CONSISTENCY-PROBE"),
		HookTechniques:   body("HOOK-PROBE"),
		QualityChecklist: body("CHECKLIST-PROBE"),
		OutlineTemplate:  body("OUTLINE-PROBE"),
		LongformPlanning: body("LONGFORM-PROBE"),
		Differentiation:  body("DIFFERENTIATION-PROBE"),
		ArcTemplates:     body("ARC-PROBE"),
		// 渐进参考：允许出现在返回里。
		ChapterGuide:     body("CHAPTER-GUIDE-PROBE"),
		DialogueWriting:  body("DIALOGUE-PROBE"),
		ChapterTemplate:  body("CHAPTER-TEMPLATE-PROBE"),
		ContentExpansion: body("EXPANSION-PROBE"),
	}
}

func alwaysOnProbes() map[string]string {
	return map[string]string{
		"AntiAITone":       "ANTIAI-TONE-PROBE",
		"EraTerminology":   "ERA-TERMINOLOGY-PROBE",
		"Consistency":      "CONSISTENCY-PROBE",
		"HookTechniques":   "HOOK-PROBE",
		"QualityChecklist": "CHECKLIST-PROBE",
		"OutlineTemplate":  "OUTLINE-PROBE",
		"LongformPlanning": "LONGFORM-PROBE",
		"Differentiation":  "DIFFERENTIATION-PROBE",
		"ArcTemplates":     "ARC-PROBE",
	}
}

// writerReferences 在任何章节号都不得包含全程参考。
func TestWriterProgressiveRefsNeverCarryAlwaysOnContent(t *testing.T) {
	refs := costRefs()
	// 覆盖边界章节与长篇深处。
	for _, chapter := range []int{0, 1, 2, 3, 4, 10, 100, 500} {
		got := WriterProgressiveRefs(refs, chapter)
		blob := marshalRefs(got)
		for name, probe := range alwaysOnProbes() {
			if strings.Contains(blob, probe) {
				t.Errorf("chapter=%d 的返回里混入了全程参考 %s", chapter, name)
			}
		}
	}
}

// 渐进参考的投放节奏必须与设计一致：教程前 3 章，模板/扩写首章。
func TestProgressiveRefDecaySchedule(t *testing.T) {
	refs := costRefs()
	cases := []struct {
		chapter            int
		wantChapterGuide   bool
		wantTemplateExpand bool
	}{
		{0, true, true},
		{1, true, true},
		{2, true, false},
		{3, true, false},
		{4, false, false},
		{50, false, false},
	}
	for _, c := range cases {
		got := WriterProgressiveRefs(refs, c.chapter)
		_, hasGuide := got["chapter_guide"]
		_, hasTemplate := got["chapter_template"]
		_, hasExpansion := got["content_expansion"]
		if hasGuide != c.wantChapterGuide {
			t.Errorf("chapter=%d chapter_guide=%v, want %v", c.chapter, hasGuide, c.wantChapterGuide)
		}
		if hasTemplate != c.wantTemplateExpand || hasExpansion != c.wantTemplateExpand {
			t.Errorf("chapter=%d 模板=%v 扩写=%v, want %v", c.chapter, hasTemplate, hasExpansion, c.wantTemplateExpand)
		}
	}
}

// 长篇深处的返回必须显著小于前 3 章——教程撤出后不该再付这份钱。
func TestProgressiveRefsShrinkAsBookGrows(t *testing.T) {
	refs := costRefs()
	early := len(marshalRefs(WriterProgressiveRefs(refs, 1)))
	late := len(marshalRefs(WriterProgressiveRefs(refs, 200)))
	if late >= early {
		t.Errorf("第 200 章的参考包 (%d) 应小于第 1 章 (%d)", late, early)
	}
}

// architectReferences 只回报"已挂载"的事实，不复制正文。
func TestArchitectReferencesOnlyReportMounted(t *testing.T) {
	tool := &ContextTool{refs: costRefs()}
	got := marshalRefs(tool.architectReferences())
	for _, probe := range alwaysOnProbes() {
		if strings.Contains(got, probe) {
			t.Errorf("architect 参考包复制了正文内容：%s", probe)
		}
	}
	if !strings.Contains(got, "mounted") {
		t.Error("architect 参考包应回报 mounted 事实")
	}
}

// 空参考不产生空条目（否则 JSON 里挂一堆空串，白占 token）。
func TestProgressiveRefsSkipEmpty(t *testing.T) {
	got := WriterProgressiveRefs(References{}, 1)
	if len(got) != 0 {
		t.Errorf("全空参考应产出空包，实际 %v", got)
	}
}

// 每个角色的全程层必须真的带上对应判据。
func TestAlwaysOnSectionsMountTheirOwnRefs(t *testing.T) {
	refs := costRefs()

	writer := renderSection(writerAlwaysOnRefs(refs))
	for _, probe := range []string{"ANTIAI-TONE-PROBE", "ERA-TERMINOLOGY-PROBE", "CONSISTENCY-PROBE", "HOOK-PROBE", "CHECKLIST-PROBE"} {
		if !strings.Contains(writer, probe) {
			t.Errorf("writer 全程层缺少 %s", probe)
		}
	}
	// writer 不该背大纲/长篇规划这类 Architect 专属判据。
	for _, probe := range []string{"OUTLINE-PROBE", "LONGFORM-PROBE"} {
		if strings.Contains(writer, probe) {
			t.Errorf("writer 全程层混入了 architect 参考 %s", probe)
		}
	}

	arch := renderSection(architectAlwaysOnRefs(refs))
	for _, probe := range []string{"OUTLINE-PROBE", "LONGFORM-PROBE", "DIFFERENTIATION-PROBE", "ARC-PROBE"} {
		if !strings.Contains(arch, probe) {
			t.Errorf("architect 全程层缺少 %s", probe)
		}
	}
}

func marshalRefs(m map[string]string) string {
	if len(m) == 0 {
		return ""
	}
	b, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func renderSection(entries []ReferenceEntry) string {
	var b strings.Builder
	for _, e := range entries {
		if strings.TrimSpace(e.Body) == "" {
			continue
		}
		b.WriteString(e.Title)
		b.WriteString("\n")
		b.WriteString(e.Body)
		b.WriteString("\n")
	}
	return b.String()
}
