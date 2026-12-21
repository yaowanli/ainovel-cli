package tui

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/voocel/ainovel-cli/internal/host"
)

type verifyDoneMsg struct {
	result *host.VerifyResult
	err    error
}

func startVerify(rt *host.Host) tea.Cmd {
	return func() tea.Msg {
		res, err := rt.Verify(context.Background())
		return verifyDoneMsg{result: res, err: err}
	}
}

func formatVerifySummary(res *host.VerifyResult) string {
	if res == nil || res.Report == nil {
		return "书级验收完成：无报告"
	}
	r := res.Report
	blocking := len(r.BlockingFindings())
	var b strings.Builder
	if blocking == 0 {
		fmt.Fprintf(&b, "✓ 书级验收通过：%d 章，0 阻塞项", r.Chapters)
	} else {
		fmt.Fprintf(&b, "✗ 书级验收未通过：%d 章，%d 阻塞项", r.Chapters, blocking)
	}
	if !r.Contract {
		b.WriteString("（contract missing，仅文本级检查）")
	}
	if len(res.Drifted) > 0 {
		fmt.Fprintf(&b, "；检测到 %d 章外部修改（请 /sync）：%s", len(res.Drifted), briefIntList(res.Drifted, 6))
	}
	findings := r.Findings
	if len(findings) > 0 {
		var parts []string
		shown := 0
		for _, f := range findings {
			if !f.Blocking() {
				continue
			}
			if shown >= 3 {
				break
			}
			parts = append(parts, f.Rule)
			shown++
		}
		if len(parts) > 0 {
			b.WriteString("；主要问题：" + strings.Join(parts, "、"))
		}
	}
	b.WriteString("；报告：meta/bookcheck.md")
	return b.String()
}
