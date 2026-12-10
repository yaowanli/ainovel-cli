package tui

import (
	"strings"
	"testing"

	"github.com/voocel/ainovel-cli/internal/aiflavor"
	"github.com/voocel/ainovel-cli/internal/host"
)

// TestFormatDeaiPlan_OrdersCandidatesByScore 面板按 overall 降序展示候选，
// 这个顺序同时就是入队顺序——最该改的章先跑。
func TestFormatDeaiPlan_OrdersCandidatesByScore(t *testing.T) {
	plan := host.DeaiPlan{
		StartChapter: 1,
		EndChapter:   4,
		Threshold:    60,
		Scanned: []host.DeaiCandidate{
			{Chapter: 1, Report: reportWithScores(1, 45)},
			{Chapter: 2, Report: reportWithScores(2, 72)},
			{Chapter: 3, Report: reportWithScores(3, 88)},
			{Chapter: 4, Report: reportWithScores(4, 30)},
		},
		Candidates: []host.DeaiCandidate{
			{Chapter: 2, Report: reportWithScores(2, 72)},
			{Chapter: 3, Report: reportWithScores(3, 88)},
		},
	}
	out := formatDeaiPlan(plan)
	for _, want := range []string{"第 1-4 章", "候选 2 章", "未达阈值 2 章", "预计：2 章"} {
		if !strings.Contains(out, want) {
			t.Fatalf("面板缺少 %q:\n%s", want, out)
		}
	}
	first := strings.Index(out, "第 3 章")
	second := strings.Index(out, "第 2 章")
	if first < 0 || second < 0 || first > second {
		t.Fatalf("候选应按 overall 降序：第 3 章(88) 在第 2 章(72) 之前:\n%s", out)
	}
}

// TestFormatAIFlavorLine_InsufficientBaseline 基线不足时展示"基线不足"而不是 -1。
func TestFormatAIFlavorLine_InsufficientBaseline(t *testing.T) {
	report := aiflavor.Report{
		Chapter: 7,
		Overall: -1,
		Dimensions: []aiflavor.Dimension{
			{Key: "vocab", Label: "词汇", Score: -1},
		},
	}
	line := formatAIFlavorLine(report)
	if !strings.Contains(line, "基线不足") || strings.Contains(line, "-1") {
		t.Fatalf("基线不足应可读: %q", line)
	}
}

func reportWithScores(chapter, overall int) aiflavor.Report {
	return aiflavor.Report{
		Chapter: chapter,
		Overall: overall,
		Dimensions: []aiflavor.Dimension{
			{Key: "vocab", Label: "词汇", Score: overall},
			{Key: "dialogue", Label: "对话", Score: overall},
		},
	}
}
