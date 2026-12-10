package tui

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/voocel/ainovel-cli/internal/aiflavor"
	"github.com/voocel/ainovel-cli/internal/host"
)

const deaiUsage = `用法：
  /deai <章号>              扫描单章，如 /deai 50
  /deai <起>-<止>            扫描范围，如 /deai 1-112
  /deai <范围> --all         强制包含范围内全部已完成章（不限 overall 阈值）
  /deai <范围> --yes         确认入队（范围超过 1 章时必填）
  /deai report <章号|范围>   查看已存报告的打磨前后对比
  /deai help                显示本帮助

/deai 先做确定性扫描（0 次 LLM），列出 AI 味偏高的章节；确认后章节进入打磨队列，
由 polisher 逐章改写，只改文风不改剧情。若创作正在运行，请先 /pause。`

// runDeai 实现 /deai 的分发。返回是否已消费本次命令。
func runDeai(m Model, args []string) (Model, bool) {
	event := func(level, summary string) {
		m.applyEvent(host.Event{Time: time.Now(), Category: "SYSTEM", Level: level, Summary: summary})
		m.refreshEventViewport()
	}
	if len(args) == 0 {
		event("info", deaiUsage)
		return m, true
	}
	switch args[0] {
	case "help", "-h", "--help":
		event("info", deaiUsage)
		return m, true
	case "report":
		runDeaiReport(m, args[1:], event)
		return m, true
	}

	all, confirmed := false, false
	rest := make([]string, 0, len(args))
	for _, arg := range args {
		switch arg {
		case "--all":
			all = true
		case "--yes", "-y":
			confirmed = true
		default:
			rest = append(rest, arg)
		}
	}
	start, end, err := parseReworkRange(strings.Join(rest, ""))
	if err != nil {
		event("error", err.Error()+"\n"+deaiUsage)
		return m, true
	}
	plan, err := m.runtime.DeaiPlanFor(start, end, all)
	if err != nil {
		event("error", "无法开始打磨："+err.Error())
		return m, true
	}
	report := formatDeaiPlan(plan)

	if len(plan.Candidates) == 0 {
		event("info", report+"\n\n没有达到阈值的章节。可用 --all 强制包含范围内全部已完成章。")
		return m, true
	}
	if !confirmed && len(plan.Candidates) > 1 {
		event("info", report+fmt.Sprintf("\n\n确认请执行：/deai %d-%d%s --yes", plan.StartChapter, plan.EndChapter, allFlag(plan.All)))
		return m, true
	}
	chapters := make([]int, 0, len(plan.Candidates))
	for _, cand := range plan.Candidates {
		chapters = append(chapters, cand.Chapter)
	}
	if _, err := m.runtime.StartDeai(chapters); err != nil {
		event("error", "入队打磨失败："+err.Error())
		return m, true
	}
	event("info", report+fmt.Sprintf("\n\n已入队第 %s 章。队列跑空后可 /deai report %d-%d 查看前后对比。",
		formatChapterList(chapters), plan.StartChapter, plan.EndChapter))
	return m, true
}

func allFlag(all bool) string {
	if all {
		return " --all"
	}
	return ""
}

// formatDeaiPlan 渲染扫描结果：候选按 overall 降序（最该改的排前面，也即入队顺序），
// 未达阈值的章只报数量，避免长列表淹没重点。
func formatDeaiPlan(plan host.DeaiPlan) string {
	var b strings.Builder
	fmt.Fprintf(&b, "去AI味扫描 第 %d-%d 章：已完成 %d 章，候选 %d 章（阈值 overall ≥ %d）",
		plan.StartChapter, plan.EndChapter, len(plan.Scanned), len(plan.Candidates), plan.Threshold)

	candidates := append([]host.DeaiCandidate(nil), plan.Candidates...)
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].Report.Overall != candidates[j].Report.Overall {
			return candidates[i].Report.Overall > candidates[j].Report.Overall
		}
		return candidates[i].Chapter < candidates[j].Chapter
	})
	for _, cand := range candidates {
		b.WriteString("\n  ")
		b.WriteString(formatAIFlavorLine(cand.Report))
	}
	if skipped := len(plan.Scanned) - len(plan.Candidates); skipped > 0 {
		fmt.Fprintf(&b, "\n未达阈值 %d 章（--all 可强制包含）", skipped)
	}
	if len(candidates) > 0 {
		fmt.Fprintf(&b, "\n预计：%d 章 × 1 次 polisher 改写（读上下文 + 定点修改 + 提交）", len(candidates))
	}
	return b.String()
}

// formatAIFlavorLine 把单份报告压成一行：总分 + 四维分。
func formatAIFlavorLine(report aiflavor.Report) string {
	overall := "基线不足"
	if report.Overall >= 0 {
		overall = fmt.Sprintf("overall %d", report.Overall)
	}
	parts := make([]string, 0, len(report.Dimensions))
	for _, dim := range report.Dimensions {
		score := "-"
		if dim.Score >= 0 {
			score = strconv.Itoa(dim.Score)
		}
		parts = append(parts, fmt.Sprintf("%s %s", dim.Label, score))
	}
	return fmt.Sprintf("第 %d 章  %s  %s", report.Chapter, overall, strings.Join(parts, " · "))
}

// runDeaiReport 展示已有报告的前后对比：同一章最多取最近两份（打磨前/后）。
func runDeaiReport(m Model, args []string, event func(level, summary string)) {
	start, end, err := parseReworkRange(strings.Join(args, ""))
	if err != nil {
		event("error", err.Error()+"\n"+deaiUsage)
		return
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("AI 味报告 第 %d-%d 章", start, end))
	found := false
	for ch := start; ch <= end; ch++ {
		history, err := m.runtime.AIFlavorHistory(ch)
		if err != nil {
			event("error", fmt.Sprintf("读取第 %d 章报告失败：%v", ch, err))
			return
		}
		if len(history) == 0 {
			continue
		}
		found = true
		b.WriteString("\n  ")
		b.WriteString(formatAIFlavorLine(history[len(history)-1]))
		if len(history) >= 2 {
			before, after := history[len(history)-2], history[len(history)-1]
			fmt.Fprintf(&b, "\n      上次 %s → 本次 %s", formatOverall(before.Overall), formatOverall(after.Overall))
		}
	}
	if !found {
		b.WriteString("\n  范围内还没有报告；先执行 /deai <范围> 生成。")
	}
	event("info", b.String())
}

func formatOverall(score int) string {
	if score < 0 {
		return "基线不足"
	}
	return strconv.Itoa(score)
}
