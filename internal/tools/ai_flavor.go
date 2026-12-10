package tools

import (
	"log/slog"
	"slices"

	"github.com/voocel/ainovel-cli/internal/aiflavor"
	"github.com/voocel/ainovel-cli/internal/domain"
	"github.com/voocel/ainovel-cli/internal/rules"
)

// aiFlavorBaselineChapters 是提交时计算 AI 味报告所用的基线窗口（最近 N 章）。
//
// 不扫全书：长篇 100+ 章时每次提交都重读全部终稿是不可接受的 IO 放大。
// 报告本来就是"与近期常态的比较"，最近 30 章足以代表当前写法；窗口大小与
// 章数一起写进报告（baseline.chapters），读报告的人能看出基线口径。
const aiFlavorBaselineChapters = 30

// structuredRules 返回本书生效的结构化规则；快照缺失时退到内置默认，
// 与 checkRules 的机械底线保持同一口径。
func (t *CommitChapterTool) structuredRules() rules.Structured {
	if snap, err := t.store.UserRules.Load(); err == nil && snap != nil {
		return snap.Structured
	}
	return rules.SystemDefaults().Structured
}

// buildAIFlavor 计算并落盘本章的 AI 味报告。提交是正文变化的唯一出口，
// 在这里重算能保证报告与终稿同步；失败只降级为日志，绝不阻断提交
// ——报告是观察层事实，不是提交前置条件。
func (t *CommitChapterTool) buildAIFlavor(chapter int, content string, progress *domain.Progress) *aiflavor.Report {
	if chapter <= 0 || content == "" {
		return nil
	}
	var baseline []string
	if progress != nil {
		completed := slices.Clone(progress.CompletedChapters)
		slices.Sort(completed)
		completed = slices.DeleteFunc(completed, func(ch int) bool { return ch == chapter })
		if len(completed) > aiFlavorBaselineChapters {
			completed = completed[len(completed)-aiFlavorBaselineChapters:]
		}
		for _, ch := range completed {
			text, err := t.store.Drafts.LoadChapterText(ch)
			if err != nil || text == "" {
				continue
			}
			baseline = append(baseline, text)
		}
	}
	report := aiflavor.Analyze(aiflavor.Input{
		Chapter:  chapter,
		Text:     content,
		Baseline: baseline,
		Rules:    t.structuredRules(),
	})
	if _, err := t.store.AIFlavor.Append(report); err != nil {
		slog.Warn("AI 味报告落盘失败（不阻断提交）",
			"module", "commit", "chapter", chapter, "err", err)
	}
	return &report
}
