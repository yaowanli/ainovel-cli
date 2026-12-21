package host

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/voocel/ainovel-cli/internal/bookcheck"
	"github.com/voocel/ainovel-cli/internal/domain"
	"github.com/voocel/ainovel-cli/internal/revision"
)

// VerifyResult 是一次 /verify 的完整结果。
type VerifyResult struct {
	Report   *domain.BookCheckReport
	Markdown string
	Drifted  []int
}

// Verify 执行书级验收：确定性 BookCheck + ChapterRecord/正文 hash 漂移检查。
// 报告会落盘到 meta/bookcheck.json / meta/bookcheck.md，作为交付前的事实依据。
func (h *Host) Verify(ctx context.Context) (*VerifyResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	report, err := bookcheck.CheckBook(h.store, bookcheck.DefaultConfig())
	if err != nil {
		return nil, err
	}
	var drifted []int
	for _, f := range report.Findings {
		if !f.Blocking() {
			continue
		}
		if f.Rule == "chapter_record_drift" || f.Rule == "chapter_record_invalid" {
			drifted = append(drifted, f.Chapters...)
		}
	}
	changes, scanErr := revision.Scan(h.store)
	if scanErr != nil {
		// 旧项目可能缺少接纳记录，或记录本身损坏；BookCheck 已把这些情况
		// 作为 finding 报告，这里只补充 note，不覆盖确定性结论。
		report.Notes = append(report.Notes, "revision.Scan: "+scanErr.Error())
	} else {
		drifted = append(drifted, revision.ChangedChapters(changes)...)
	}
	drifted = uniqueSortedInts(drifted)
	md := bookcheck.Markdown(report)
	if err := bookcheck.SaveReport(h.store, report); err != nil {
		return nil, fmt.Errorf("保存 BookCheck 报告失败：%w", err)
	}
	return &VerifyResult{Report: report, Markdown: md, Drifted: drifted}, nil
}

// verifyForExport 是导出前的门禁：有阻塞项或外部修改漂移时拒绝导出（--force 放行）。
func (h *Host) verifyForExport(ctx context.Context, force bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	report, err := bookcheck.CheckBook(h.store, bookcheck.DefaultConfig())
	if err != nil {
		return err
	}
	if saveErr := bookcheck.SaveReport(h.store, report); saveErr != nil {
		// 报告写失败不阻断导出，但要让调用方看见
		return fmt.Errorf("保存 BookCheck 报告失败：%w", saveErr)
	}
	blocking := report.BlockingFindings()
	if len(blocking) == 0 {
		return nil
	}
	if force {
		return nil
	}
	var parts []string
	drift := false
	for i, f := range blocking {
		if f.Rule == "chapter_record_drift" || f.Rule == "chapter_record_invalid" {
			drift = true
		}
		if i >= 5 {
			continue
		}
		parts = append(parts, fmt.Sprintf("[%s/%s] %s", f.Severity, f.Rule, f.Message))
	}
	hint := "请先修复后重试 /verify；或使用 --force 强制导出（会在报告中留痕）"
	if drift {
		hint = "检测到手动修改的章节正文，请先执行 /sync 接纳修订后再导出；或使用 --force 强制导出"
	}
	return fmt.Errorf("导出前书级验收未通过（%d 项阻塞）：%s；%s", len(blocking), strings.Join(parts, "；"), hint)
}

func uniqueSortedInts(xs []int) []int {
	if len(xs) == 0 {
		return nil
	}
	sort.Ints(xs)
	out := xs[:0]
	for i, x := range xs {
		if i > 0 && x == out[len(out)-1] {
			continue
		}
		out = append(out, x)
	}
	return out
}
