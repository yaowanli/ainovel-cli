package host

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/voocel/ainovel-cli/internal/aiflavor"
	"github.com/voocel/ainovel-cli/internal/domain"
	"github.com/voocel/ainovel-cli/internal/rules"
)

// DeaiThreshold 是 /deai 默认候选阈值：Overall 达到该分数才入队。
// 它是命令参数，不写规则快照——阈值只影响"这次选哪些章"，不影响创作规则。
const DeaiThreshold = 60

// deaiBaselineChapters 与 commit 时的报告口径一致：最近 N 章作为基线。
const deaiBaselineChapters = 30

// DeaiCandidate 是 /deai 面板上的一行：章号 + 报告。Overall < 0 表示基线不足。
type DeaiCandidate struct {
	Chapter int
	Report  aiflavor.Report
}

// DeaiPlan 是扫描结果与入队范围。确认后才写 Progress。
type DeaiPlan struct {
	StartChapter int
	EndChapter   int
	All          bool
	Scanned      []DeaiCandidate
	Candidates   []DeaiCandidate
	Threshold    int
}

// DeaiPlanFor 扫描范围内已完成章节并筛出候选。纯读 + 落盘报告，不改队列。
//
// 只接受 Engine 未运行的状态：打磨队列会改写流程，若创作正跑到一半，
// 入队会让状态在"正在写新章"和"正在打磨旧章"之间来回切换。暂停后入队最清晰。
func (h *Host) DeaiPlanFor(start, end int, all bool) (DeaiPlan, error) {
	if start <= 0 || end < start {
		return DeaiPlan{}, fmt.Errorf("打磨范围非法：%d-%d", start, end)
	}
	if err := h.deaiEngineNeed(); err != nil {
		return DeaiPlan{}, err
	}
	progress, err := h.store.Progress.Load()
	if err != nil {
		return DeaiPlan{}, err
	}
	if progress == nil {
		return DeaiPlan{}, fmt.Errorf("progress 未初始化")
	}
	maxDone := progress.LatestCompleted()
	if end > maxDone {
		return DeaiPlan{}, fmt.Errorf("第 %d 章尚未完成，最多可打磨到第 %d 章", end, maxDone)
	}
	scanned, err := h.scanAIFlavor(progress, start, end)
	if err != nil {
		return DeaiPlan{}, err
	}
	plan := DeaiPlan{StartChapter: start, EndChapter: end, All: all, Scanned: scanned, Threshold: DeaiThreshold}
	for _, cand := range scanned {
		if all || cand.Report.Overall >= DeaiThreshold {
			plan.Candidates = append(plan.Candidates, cand)
		}
	}
	return plan, nil
}

// StartDeai 把候选章写入打磨队列并拉起引擎。调用方须先向作者确认。
//
// 不经过 Editor 评审：/deai 是用户显式发起，章节范围本身就是裁定结果。
// polisher 只改不判，所以队列里不需要"待评审"状态。
func (h *Host) StartDeai(chapters []int) (*domain.Progress, error) {
	h.interMu.Lock()
	defer h.interMu.Unlock()

	if err := h.deaiEngineNeed(); err != nil {
		return nil, err
	}
	running := h.engine.isRunning()
	progress, err := h.store.Progress.EnqueuePolish(chapters, "去AI味")
	if err != nil {
		return nil, err
	}
	h.emitEvent(Event{
		Time: time.Now(), Category: "SYSTEM", Level: "info",
		Summary: fmt.Sprintf("已加入打磨队列：%s，共 %d 章。Engine 将逐章派 polisher 去 AI 味，只改文风不改剧情。",
			domain.CompactChapterList(chapters), len(chapters)),
	})
	if !running {
		if err := h.launchReworkEngine(); err != nil {
			h.emitEvent(Event{Time: time.Now(), Category: "ERROR", Level: "error",
				Summary: "打磨队列已建立但引擎启动失败：" + err.Error() +
					"。请用 /resume 重试，或手动继续创作以消费队列。"})
			return progress, err
		}
	}
	return progress, nil
}

// deaiEngineNeed 挡住无法执行打磨的场景。与 /rework 的差别：运行中直接拒绝，
// 因为打磨是"改旧章"，用户应先暂停、确认范围后再入队。
func (h *Host) deaiEngineNeed() error {
	h.mu.Lock()
	state, cocreating, ex := h.lifecycle, h.cocreating, h.exclusive
	h.mu.Unlock()

	if cocreating {
		return fmt.Errorf("阶段共创进行中，无法开始打磨；请先结束共创再 /deai")
	}
	if ex != "" {
		return fmt.Errorf("%s进行中，无法开始打磨；请先完成后再 /deai", ex)
	}
	switch state {
	case lifecycleRunning:
		return fmt.Errorf("创作进行中，无法开始打磨；请先 /pause 暂停后再 /deai")
	case lifecycleCompleted:
		return fmt.Errorf("本书已完结，/deai 无处可打磨；请先 /reopen 重开")
	}
	return nil
}

// scanAIFlavor 对范围内每个已完成章计算报告并落盘。基线取范围内外的其他已完成章，
// 保证"同一章在不同批次扫描"得到相同口径（只取决于全书完成章与本章正文）。
func (h *Host) scanAIFlavor(progress *domain.Progress, start, end int) ([]DeaiCandidate, error) {
	completed := slices.Clone(progress.CompletedChapters)
	slices.Sort(completed)
	completedSet := make(map[int]struct{}, len(completed))
	for _, ch := range completed {
		completedSet[ch] = struct{}{}
	}
	structured := h.structuredRules()

	out := make([]DeaiCandidate, 0, end-start+1)
	for ch := start; ch <= end; ch++ {
		if _, ok := completedSet[ch]; !ok {
			continue
		}
		text, err := h.store.Drafts.LoadChapterText(ch)
		if err != nil {
			return nil, fmt.Errorf("读取第 %d 章终稿: %w", ch, err)
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		baseline := make([]string, 0, deaiBaselineChapters)
		for _, other := range completed {
			if other == ch {
				continue
			}
			otherText, err := h.store.Drafts.LoadChapterText(other)
			if err != nil || otherText == "" {
				continue
			}
			baseline = append(baseline, otherText)
		}
		if len(baseline) > deaiBaselineChapters {
			baseline = baseline[len(baseline)-deaiBaselineChapters:]
		}
		report := aiflavor.Analyze(aiflavor.Input{
			Chapter:  ch,
			Text:     text,
			Baseline: baseline,
			Rules:    structured,
		})
		if _, err := h.store.AIFlavor.Append(report); err != nil {
			return nil, fmt.Errorf("保存第 %d 章 AI 味报告: %w", ch, err)
		}
		out = append(out, DeaiCandidate{Chapter: ch, Report: report})
	}
	return out, nil
}

// structuredRules 与 commit/check 同源：用户规则快照缺失时退到内置默认。
func (h *Host) structuredRules() rules.Structured {
	if snap, err := h.store.UserRules.Load(); err == nil && snap != nil {
		return snap.Structured
	}
	return rules.SystemDefaults().Structured
}

// AIFlavorHistory 返回某章按写入顺序排列的全部报告，供 /deai report 展示前后对比。
func (h *Host) AIFlavorHistory(chapter int) ([]aiflavor.Report, error) {
	return h.store.AIFlavor.LoadHistory(chapter)
}
