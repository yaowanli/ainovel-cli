package bookcheck

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/voocel/ainovel-cli/internal/domain"
)

func itoa(n int) string { return strconv.Itoa(n) }

func formatScore(f float64) string { return strconv.FormatFloat(f, 'f', 2, 64) }

// Markdown 把机读报告渲染成人读摘要，落盘 meta/bookcheck.md。
func Markdown(r *domain.BookCheckReport) string {
	if r == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# BookCheck Report\n\n")
	fmt.Fprintf(&b, "- 生成时间：%s\n", r.GeneratedAt)
	fmt.Fprintf(&b, "- 章节数：%d\n", r.Chapters)
	fmt.Fprintf(&b, "- Contract：%v\n", r.Contract)
	fmt.Fprintf(&b, "- 统计：段落 %d，句子 %d，重复段落 %d，重复句子 %d，ASCII 引号 %d，不配对引号 %d\n\n",
		r.Stats.Paragraphs, r.Stats.Sentences, r.Stats.DuplicateBlocks, r.Stats.DuplicateSents,
		r.Stats.ASCIIQuotes, r.Stats.UnbalancedQuote)
	for _, note := range r.Notes {
		fmt.Fprintf(&b, "> %s\n", note)
	}
	if len(r.Notes) > 0 {
		b.WriteString("\n")
	}
	findings := append([]domain.Finding(nil), r.Findings...)
	sort.SliceStable(findings, func(i, j int) bool {
		return severityRank(findings[i].Severity) < severityRank(findings[j].Severity)
	})
	if len(findings) == 0 {
		b.WriteString("无 finding。\n")
		return b.String()
	}
	blocking := 0
	for _, f := range findings {
		if f.Blocking() {
			blocking++
		}
	}
	fmt.Fprintf(&b, "阻塞项：%d / %d\n\n", blocking, len(findings))
	for _, f := range findings {
		chs := make([]string, len(f.Chapters))
		for i, ch := range f.Chapters {
			chs[i] = strconv.Itoa(ch)
		}
		fmt.Fprintf(&b, "- [%s] %s", f.Severity, f.Rule)
		if len(chs) > 0 {
			fmt.Fprintf(&b, "（第 %s 章）", strings.Join(chs, "、"))
		}
		if f.Message != "" {
			fmt.Fprintf(&b, "：%s", f.Message)
		}
		if f.RepairKind != "" {
			fmt.Fprintf(&b, " [repair=%s]", f.RepairKind)
		}
		b.WriteString("\n")
		if f.Evidence != "" {
			fmt.Fprintf(&b, "  - 证据：%s\n", f.Evidence)
		}
	}
	return b.String()
}

func severityRank(s domain.Severity) int {
	switch s {
	case domain.SeverityCritical:
		return 0
	case domain.SeverityError:
		return 1
	case domain.SeverityWarning:
		return 2
	default:
		return 3
	}
}
