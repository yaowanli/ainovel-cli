package tools

import (
	"fmt"
	"strings"
)

// References 嵌入的参考资料。
//
// 分两层投放，理由是成本而不是可读性：
//
//   - AlwaysOn（判据表/词汇表/模板）：与章节号无关，第 200 章照样会写错称谓，
//     所以必须全程在场。这类内容进 system prompt，由 prompt cache 承担重复成本——
//     同一本书的 writer 每次 spawn 都命中同一缓存桶，重复部分按缓存价计费。
//   - Progressive（写作教程）：学会就不再需要，随章节推进逐步撤出。
//     撤出必须发生在上下文里，所以留在 novel_context 的返回里按章裁剪。
//
// 早前所有参考都塞在 novel_context 返回里，等于每章把同一份静态资料按全价重发一遍；
// 长篇下这是单笔最大的重复开销。
type References struct {
	// V0
	ChapterGuide      string
	HookTechniques    string
	QualityChecklist  string
	OutlineTemplate   string
	CharacterTemplate string
	ChapterTemplate   string
	// V1
	Consistency      string
	ContentExpansion string
	DialogueWriting  string
	// V2
	StyleReference   string // 风格补充参考（可为空）
	EraTerminology   string // 题材包内的时代称谓对照表（静态资料，可作机械检查依据）
	LongformPlanning string // 通用长篇规划参考
	Differentiation  string // 通用差异化设计参考
	ArcTemplates     string // 题材弧型模板（按 style 加载，可为空）
	AntiAITone       string // 去 AI 味判据库（writer/editor 共用，全程注入）
	ShortStoryGuide  string // 短故事写作参考（番茄短故事作家课堂要点；短篇规划/前几章使用）
}

// ReferenceEntry 是单条参考资料及其呈现标题。
type ReferenceEntry struct {
	Title string
	Body  string
}

// writerAlwaysOnRefs 是 Writer 全程需要的静态参考。
//
// 去 AI 味判据与时代称谓表是机械判据，不是写作教程：任何一章都可能撞上，
// 不能因为"写到后面了"就撤掉。consistency/hook/checklist 同理，是提交前自审的对照项。
func writerAlwaysOnRefs(r References) []ReferenceEntry {
	return []ReferenceEntry{
		{Title: "去 AI 味判据", Body: r.AntiAITone},
		{Title: "时代称谓对照表", Body: r.EraTerminology},
		{Title: "一致性检查", Body: r.Consistency},
		{Title: "钩子技法", Body: r.HookTechniques},
		{Title: "质量检查清单", Body: r.QualityChecklist},
	}
}

// architectAlwaysOnRefs 是 Architect 全程需要的静态参考（规划期全程在场）。
// Editor 复用同一组：它走 novel_context(chapter=0) 拿参考包，判据与规划同源。
func architectAlwaysOnRefs(r References) []ReferenceEntry {
	return []ReferenceEntry{
		{Title: "去 AI 味判据", Body: r.AntiAITone},
		{Title: "时代称谓对照表", Body: r.EraTerminology},
		{Title: "大纲模板", Body: r.OutlineTemplate},
		{Title: "角色模板", Body: r.CharacterTemplate},
		{Title: "长篇规划参考", Body: r.LongformPlanning},
		{Title: "差异化设计参考", Body: r.Differentiation},
		{Title: "弧型模板", Body: r.ArcTemplates},
		{Title: "风格补充参考", Body: r.StyleReference},
	}
}

// ShortStorySection 返回短故事全程参考段（只供 architect_short 与前几章 writer 使用）。
func (r References) ShortStorySection() string {
	return RenderReferenceSection("短故事写作参考", []ReferenceEntry{
		{Title: "短故事写作参考", Body: r.ShortStoryGuide},
	})
}

// WriterAlwaysOnSection 返回 Writer 的全程参考段，挂在 writer 系统提示词尾部。
func (r References) WriterAlwaysOnSection() string {
	return RenderReferenceSection("全程参考资料", writerAlwaysOnRefs(r))
}

// ArchitectAlwaysOnSection 返回 Architect/Editor 的全程参考段。
func (r References) ArchitectAlwaysOnSection() string {
	return RenderReferenceSection("全程参考资料", architectAlwaysOnRefs(r))
}

// RenderReferenceSection 把参考条目渲染成一段 markdown。空条目返回 ""，
// 让"没有题材包"的情形保持系统提示词逐字节不变。
func RenderReferenceSection(heading string, entries []ReferenceEntry) string {
	var b strings.Builder
	for _, entry := range entries {
		body := strings.TrimSpace(entry.Body)
		if body == "" {
			continue
		}
		if b.Len() == 0 {
			b.WriteString("## " + heading + "\n\n")
			b.WriteString("以下资料全程适用，与章节号无关；请在每次创作时对照执行。\n\n")
		}
		b.WriteString("### " + entry.Title + "\n\n")
		b.WriteString(body)
		b.WriteString("\n\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// WriterProgressiveRefs 返回按章节递减投放的写作教程。
//
// 教程是"学会就不再需要"的内容：前 3 章给完整写作指南（学会技巧），
// 首章额外给结构模板与扩写技法（此时还没有既有结构可参照）。
func WriterProgressiveRefs(r References, chapter int) map[string]string {
	refs := map[string]string{}
	add := func(k, v string) {
		if v != "" {
			refs[k] = v
		}
	}
	if chapter <= 3 {
		add("chapter_guide", r.ChapterGuide)
		add("dialogue_writing", r.DialogueWriting)
		add("style_reference", r.StyleReference)
		add("short_story_guide", r.ShortStoryGuide)
	}
	if chapter <= 1 {
		add("chapter_template", r.ChapterTemplate)
		add("content_expansion", r.ContentExpansion)
	}
	return refs
}

// writerReferences 组装 novel_context 返回里的渐进式参考包。
// 全程参考不在此列——它们由 WriterAlwaysOnSection 挂进系统提示词。
func (t *ContextTool) writerReferences(chapter int) map[string]string {
	return WriterProgressiveRefs(t.refs, chapter)
}

// architectReferences 保留给 novel_context 的参考包字段作为兜底快照。
// Architect/Editor 的全程参考已挂进各自系统提示词，这里不再重复注入正文内容，
// 只回报"已挂载哪些条目"的事实，便于诊断参考包是否装配成功。
func (t *ContextTool) architectReferences() map[string]string {
	refs := map[string]string{}
	for _, entry := range architectAlwaysOnRefs(t.refs) {
		if strings.TrimSpace(entry.Body) != "" {
			refs[fmt.Sprintf("system_prompt:%s", entry.Title)] = "mounted"
		}
	}
	return refs
}
