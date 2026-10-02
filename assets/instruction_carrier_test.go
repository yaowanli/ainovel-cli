package assets

import (
	"strings"
	"testing"
)

// TestPromptsOwnToolGuidance 确认被移出工具返回体的指令确实落在了 prompt 里，
// 而不是随字段一起被删掉。
//
// 背景：这些约束早前以 novel_context._usage、forward_continuity.note、
// next_step 等形式塞在工具返回 JSON 里。那样既不可 eval 覆盖，也让模型无法从
// 结构上区分事实与对自己的命令，所以统一收敛到 prompt。
// 这里只断言关键锚点，避免把 writer.md 锁成逐字节快照。
func TestPromptsOwnToolGuidance(t *testing.T) {
	b := Load("default", LoadOptions{})

	writerAnchors := map[string]string{
		"episodic 容器用法": "重复缺陷",              // 原 novel_context._usage
		"后续章不可改约束":      "locked_chapters",   // 原 forward_continuity.note
		"收官纪律":          "finale_volume",     // 原 working_memory.finale
		"写草稿后回读并自审":     "check_consistency", // 原 draft_chapter.next_step
	}
	for name, anchor := range writerAnchors {
		if !strings.Contains(b.Prompts.Writer, anchor) {
			t.Errorf("writer.md 缺 %s 的锚点 %q——指令可能随字段一起被删掉了", name, anchor)
		}
	}

	// architect 的设定审查闭环：原 audit_foundation.next_action。
	if !strings.Contains(b.Prompts.ArchitectShort, "novel_context") {
		t.Error("architect_short 缺 novel_context 引用，审查闭环约束可能丢失")
	}
}

// TestWriterPromptReferencesAlwaysOnSection 确认 writer prompt 指向的是
// 全程参考资料段，而不是已经搬走的 reference_pack.references.anti_ai_tone。
func TestWriterPromptReferencesAlwaysOnSection(t *testing.T) {
	b := Load("default", LoadOptions{})
	if strings.Contains(b.Prompts.Writer, "reference_pack.references.anti_ai_tone") {
		t.Error("writer.md 仍在引用 reference_pack.references.anti_ai_tone，该字段已随全程参考段移入系统提示词")
	}
}

// TestAlwaysOnReferencesAreMounted 全程参考必须真的挂进系统提示词，
// 否则就是"从 tool result 删了但没补上"的静默能力退化。
func TestAlwaysOnReferencesAreMounted(t *testing.T) {
	b := Load("default", LoadOptions{})
	section := b.References.WriterAlwaysOnSection()
	if !strings.Contains(section, "去 AI 味判据") {
		t.Error("writer 全程参考段缺去 AI 味判据")
	}
	assembled := BuildWriterAgentPrompt(b, "")
	if !strings.Contains(assembled, section) {
		t.Error("BuildWriterAgentPrompt 未挂上全程参考段")
	}
	if !strings.Contains(assembled, b.References.ArchitectAlwaysOnSection()) {
		// writer 不应挂 architect 那组，但提示词里也不该凭空多出规划参考。
		if strings.Contains(assembled, "弧型模板") {
			t.Error("writer 提示词混入了 architect 参考段")
		}
	}
}
