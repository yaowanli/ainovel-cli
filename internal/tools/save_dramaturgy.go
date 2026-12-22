package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/voocel/agentcore/schema"
	"github.com/voocel/ainovel-cli/internal/domain"
	"github.com/voocel/ainovel-cli/internal/errs"
	"github.com/voocel/ainovel-cli/internal/llmcontract"
	"github.com/voocel/ainovel-cli/internal/store"
)

// SaveDramaturgyTool 保存 Editor 的戏剧性审查报告（meta/dramaturgy.json/md）。
// 它只产出报告，不修改 Progress、不触发返工、不参与 BookCheck 门禁。
type SaveDramaturgyTool struct {
	store *store.Store
}

func NewSaveDramaturgyTool(store *store.Store) *SaveDramaturgyTool {
	return &SaveDramaturgyTool{store: store}
}

func (t *SaveDramaturgyTool) Name() string { return "save_dramaturgy" }
func (t *SaveDramaturgyTool) Description() string {
	return "保存戏剧性审查报告（场景目标/阻碍/转折/代价 + 高潮章选择与代价）。" +
		"只写 meta/dramaturgy.json 与 meta/dramaturgy.md，作为编辑层报告；不改变进度、不触发返工。"
}
func (t *SaveDramaturgyTool) Label() string                          { return "保存戏剧性审查" }
func (t *SaveDramaturgyTool) ReadOnly(_ json.RawMessage) bool        { return false }
func (t *SaveDramaturgyTool) ConcurrencySafe(_ json.RawMessage) bool { return false }
func (t *SaveDramaturgyTool) StrictSchema() bool                     { return true }

func (t *SaveDramaturgyTool) Schema() map[string]any {
	sceneSchema := schema.Object(
		schema.Property("scene_id", schema.String("契约场景 id")).Required(),
		schema.Property("verdict", schema.Enum("场景戏剧性结论", "pass", "warning", "fail")).Required(),
		schema.Property("evidence", schema.String("原文证据：目标/阻碍/转折/代价在正文的落点")).Required(),
		schema.Property("suggestion", schema.String("改进建议；无则空字符串")).Required(),
	)
	climaxSchema := schema.Object(
		schema.Property("chapter", schema.Int("高潮章号")).Required(),
		schema.Property("choice_present", schema.Bool("正文是否出现角色主动选择")).Required(),
		schema.Property("cost_present", schema.Bool("正文是否出现选择带来的代价")).Required(),
		schema.Property("verdict", schema.Enum("高潮章结论", "pass", "warning", "fail")).Required(),
		schema.Property("evidence", schema.String("原文证据")).Required(),
		schema.Property("suggestion", schema.String("改进建议；无则空字符串")).Required(),
	)
	return schema.Object(
		schema.Property("scope", schema.Enum("审查范围", "global", "arc")).Required(),
		schema.Property("chapter", schema.Int("审查落点章节号；全局审阅填最新章节号")).Required(),
		schema.Property("verdict", schema.Enum("整体结论", "pass", "warning", "fail")).Required(),
		schema.Property("summary", schema.String("一句话总结")).Required(),
		schema.Property("scenes", schema.Array("逐场景戏剧性评价", sceneSchema)).Required(),
		schema.Property("climax", llmcontract.Nullable(climaxSchema)).Required(),
	)
}

func (t *SaveDramaturgyTool) Execute(_ context.Context, args json.RawMessage) (json.RawMessage, error) {
	var r domain.DramaturgyReview
	if err := json.Unmarshal(args, &r); err != nil {
		return nil, fmt.Errorf("invalid args: %w: %w", errs.ErrToolArgs, err)
	}
	r.Scope = strings.TrimSpace(r.Scope)
	if r.Scope == "" {
		r.Scope = "global"
	}
	r.Verdict = strings.ToLower(strings.TrimSpace(r.Verdict))
	if !validDramaVerdict(r.Verdict) {
		return nil, fmt.Errorf("verdict 只能是 pass/warning/fail: %w", errs.ErrToolArgs)
	}
	if strings.TrimSpace(r.Summary) == "" {
		r.Summary = "（无总结）"
	}
	r.ReviewedAt = time.Now().Format(time.RFC3339)
	if err := t.store.BookCheck.SaveDramaturgy(r, RenderDramaturgyMarkdown(r)); err != nil {
		return nil, fmt.Errorf("save dramaturgy review: %w: %w", errs.ErrStoreWrite, err)
	}
	return json.Marshal(map[string]any{
		"ok": true, "verdict": r.Verdict, "scope": r.Scope,
		"report": "meta/dramaturgy.md", "blocking": false,
	})
}

func validDramaVerdict(v string) bool {
	return v == "pass" || v == "warning" || v == "fail"
}

// RenderDramaturgyMarkdown 把戏剧性报告渲染为人读 markdown。
func RenderDramaturgyMarkdown(r domain.DramaturgyReview) string {
	var b strings.Builder
	b.WriteString("# Dramaturgy Review\n\n")
	fmt.Fprintf(&b, "- 范围：%s（第 %d 章）\n", r.Scope, r.Chapter)
	fmt.Fprintf(&b, "- 结论：%s\n", r.Verdict)
	fmt.Fprintf(&b, "- 生成时间：%s\n\n", r.ReviewedAt)
	fmt.Fprintf(&b, "## 总结\n\n%s\n\n", r.Summary)
	if len(r.Scenes) > 0 {
		b.WriteString("## 场景戏剧性\n\n")
		for _, s := range r.Scenes {
			fmt.Fprintf(&b, "- **%s** [%s]：%s", s.SceneID, s.Verdict, s.Evidence)
			if s.Suggestion != "" {
				fmt.Fprintf(&b, "（建议：%s）", s.Suggestion)
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	if r.Climax != nil {
		b.WriteString("## 高潮章\n\n")
		fmt.Fprintf(&b, "- 第 %d 章 [%s]：选择=%v，代价=%v\n", r.Climax.Chapter, r.Climax.Verdict, r.Climax.ChoicePresent, r.Climax.CostPresent)
		fmt.Fprintf(&b, "  - 证据：%s\n", r.Climax.Evidence)
		if r.Climax.Suggestion != "" {
			fmt.Fprintf(&b, "  - 建议：%s\n", r.Climax.Suggestion)
		}
	}
	b.WriteString("\n> 本报告为编辑层参考，不参与 BookCheck 确定性门禁。\n")
	return b.String()
}
