package tools

import (
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/voocel/ainovel-cli/internal/bookcheck"
	"github.com/voocel/ainovel-cli/internal/domain"
	"github.com/voocel/ainovel-cli/internal/errs"
	"github.com/voocel/ainovel-cli/internal/store"
)

// commitDeferredRules 是“提交时不阻塞、留给完结/导出处置”的结构性规则：
// 跨章重复与冷开场超长必须改前文或整体结构，阻塞当前章没有意义。
var commitDeferredRules = map[string]bool{
	"duplicate_paragraph":      true,
	"near_duplicate_paragraph": true,
	"duplicate_sentence":       true,
	"cold_open_over_budget":    true,
	"chapter_record_drift":     true,
}

// commitBookCheck 在 commit_chapter 落盘前执行增量书级检查。
// 返回 summary 供 commit 输出；若存在当场可改的阻塞项则返回 ErrsPrecondition。
func (t *CommitChapterTool) commitBookCheck(a commitArgs, content string) (*bookcheck.Summary, error) {
	contract, err := t.store.Contract.Load()
	if err != nil {
		return nil, fmt.Errorf("commit bookcheck: load contract: %w: %w", errs.ErrStoreRead, err)
	}
	if contract != nil {
		if err := validateContractClaims(contract, a.Chapter, a.SceneIDs, a.BeatIDs, "commit_chapter"); err != nil {
			return nil, err
		}
	}
	report, err := bookcheck.CheckChapter(t.store, a.Chapter, content, bookcheck.DefaultConfig())
	if err != nil {
		return nil, fmt.Errorf("commit bookcheck: %w: %w", errs.ErrStoreRead, err)
	}
	summary := bookcheck.Summarize(report, 8)
	var blocking []domain.Finding
	for _, f := range report.Findings {
		if !f.Blocking() || commitDeferredRules[f.Rule] {
			continue
		}
		blocking = append(blocking, f)
	}
	if len(blocking) > 0 {
		var parts []string
		for _, f := range blocking {
			parts = append(parts, fmt.Sprintf("[%s/%s] %s", f.Severity, f.Rule, f.Message))
		}
		return summary, fmt.Errorf("第 %d 章未通过书级前置检查，请先修正：%s: %w",
			a.Chapter, strings.Join(parts, "；"), errs.ErrToolPrecondition)
	}
	return summary, nil
}

// completeWithBookCheck 是完结判定统一门禁：
//   - 全量 BookCheck 写入 meta/bookcheck.json/md；
//   - 有阻塞项时不 MarkComplete，而是生成 RepairBrief 并把相关章节入队返工；
//   - 无阻塞项才 MarkComplete。
//
// 返回 true 表示本书已进入 PhaseComplete。
func (t *CommitChapterTool) completeWithBookCheck(progress *domain.Progress) (bool, error) {
	return completeWithBookCheck(t.store, progress)
}

// completeWithBookCheck 是所有完结触发点共用的门禁实现。
func completeWithBookCheck(st *store.Store, progress *domain.Progress) (bool, error) {
	report, err := bookcheck.CheckBook(st, bookcheck.DefaultConfig())
	if err != nil {
		return false, fmt.Errorf("完成前书级检查失败: %w", err)
	}
	if err := bookcheck.SaveReport(st, report); err != nil {
		slog.Warn("保存书级检查报告失败", "module", "tools", "err", err)
	}
	if blocking := report.BlockingFindings(); len(blocking) > 0 {
		// 手改漂移不是章节质量问题，不能交给 Writer 重写覆盖用户正文；
		// 必须先通过 /sync 把用户修订重新接纳进事实层。
		for _, f := range blocking {
			if f.Rule == "chapter_record_drift" || f.Rule == "chapter_record_invalid" {
				return false, fmt.Errorf("完结门禁未通过：%s；检测到章节正文与接纳记录不一致，请先执行 /sync 接纳修订: %w",
					f.Message, errs.ErrToolPrecondition)
			}
		}
		if err := enqueueBookCheckRepairs(st, report, progress); err != nil {
			return false, fmt.Errorf("生成书级返工队列失败: %w", err)
		}
		return false, nil
	}
	if err := st.Progress.MarkComplete(); err != nil {
		return false, fmt.Errorf("mark book complete: %w: %w", errs.ErrStoreWrite, err)
	}
	return true, nil
}

// enqueueBookCheckRepairs 把 blocking findings 按章聚合成 RepairBrief 并入队。
func enqueueBookCheckRepairs(st *store.Store, report *domain.BookCheckReport, progress *domain.Progress) error {
	if progress == nil || len(progress.CompletedChapters) == 0 {
		return nil
	}
	completed := make(map[int]struct{}, len(progress.CompletedChapters))
	for _, ch := range progress.CompletedChapters {
		completed[ch] = struct{}{}
	}
	lastChapter := progress.LatestCompleted()
	byChapter := make(map[int][]domain.Finding)
	for _, f := range report.Findings {
		if !f.Blocking() {
			continue
		}
		chs := f.Chapters
		if len(chs) == 0 {
			// 章数不一致等无章号 finding：落到末章，保证队列非空。
			chs = []int{lastChapter}
		}
		for _, ch := range chs {
			if _, ok := completed[ch]; !ok {
				// 未完成章（例如契约中的未来章）不能进入 PendingRewrites。
				if lastChapter > 0 {
					ch = lastChapter
				} else {
					continue
				}
			}
			byChapter[ch] = append(byChapter[ch], f)
		}
	}
	if len(byChapter) == 0 {
		return nil
	}
	chapters := make([]int, 0, len(byChapter))
	for ch := range byChapter {
		chapters = append(chapters, ch)
	}
	sort.Ints(chapters)
	now := time.Now().Format(time.RFC3339)
	cfg := bookcheck.DefaultConfig()
	for _, ch := range chapters {
		fs := byChapter[ch]
		kind := domain.RepairRewrite
		for _, f := range fs {
			if f.RepairKind == domain.RepairCompress {
				kind = domain.RepairCompress
				break
			}
			if f.RepairKind != "" {
				kind = f.RepairKind
			}
		}
		var reasons, rules []string
		for _, f := range fs {
			reasons = append(reasons, fmt.Sprintf("[%s] %s", f.Rule, f.Message))
			rules = append(rules, f.Rule)
		}
		brief := domain.RepairBrief{
			ID:        fmt.Sprintf("bookcheck-%s-ch%02d", time.Now().Format("20060102T150405"), ch),
			Kind:      kind,
			Chapters:  []int{ch},
			Reason:    strings.Join(reasons, "；"),
			Findings:  rules,
			CreatedAt: now,
		}
		if kind == domain.RepairCompress {
			brief.TargetWords = cfg.MaxNonFullWords
		}
		if err := st.RepairBriefs.Put(brief); err != nil {
			return fmt.Errorf("save repair brief: %w: %w", errs.ErrStoreWrite, err)
		}
	}
	// 先把 Queue 去重合并，再切 Flow=rewriting。SetPendingRewrites 只改队列，
	// Flow 切换必须显式执行，否则 Router 仍会按 writing 续写而不是重写。
	queue := append([]int(nil), chapters...)
	for _, ch := range progress.PendingRewrites {
		if !slices.Contains(queue, ch) {
			queue = append(queue, ch)
		}
	}
	sort.Ints(queue)
	reason := fmt.Sprintf("BookCheck 完结门禁未通过（%d 项阻塞），需修复后再完结", len(report.BlockingFindings()))
	if err := st.Progress.SetPendingRewrites(queue, reason); err != nil {
		return fmt.Errorf("set pending rewrites: %w: %w", errs.ErrStoreWrite, err)
	}
	if err := st.Progress.SetFlow(domain.FlowRewriting); err != nil {
		return fmt.Errorf("set flow rewriting: %w: %w", errs.ErrStoreWrite, err)
	}
	return nil
}

// enqueueDeferredBookFindings 把提交期不阻塞、需整章返工的结构性 finding
// （跨章重复、冷开场超长等）转成 RepairBrief + PendingRewrites，供 FlowRewriting 消费。
func enqueueDeferredBookFindings(st *store.Store, summary *bookcheck.Summary, progress *domain.Progress) error {
	if summary == nil || progress == nil || len(progress.CompletedChapters) == 0 {
		return nil
	}
	completed := make(map[int]struct{}, len(progress.CompletedChapters))
	for _, ch := range progress.CompletedChapters {
		completed[ch] = struct{}{}
	}
	byChapter := make(map[int][]domain.Finding)
	for _, f := range summary.Findings {
		if !f.Blocking() || !commitDeferredRules[f.Rule] {
			continue
		}
		for _, ch := range f.Chapters {
			if _, ok := completed[ch]; !ok {
				continue
			}
			byChapter[ch] = append(byChapter[ch], f)
		}
	}
	if len(byChapter) == 0 {
		return nil
	}
	chapters := make([]int, 0, len(byChapter))
	for ch := range byChapter {
		chapters = append(chapters, ch)
	}
	sort.Ints(chapters)
	now := time.Now().Format(time.RFC3339)
	for _, ch := range chapters {
		if err := saveRepairBrief(st, ch, byChapter[ch], now); err != nil {
			return err
		}
	}
	queue := append([]int(nil), chapters...)
	for _, ch := range progress.PendingRewrites {
		if !slices.Contains(queue, ch) {
			queue = append(queue, ch)
		}
	}
	sort.Ints(queue)
	reason := fmt.Sprintf("BookCheck 发现 %d 项结构性问题（重复/冷开场超长），需返工修复", len(chapters))
	if err := st.Progress.SetPendingRewrites(queue, reason); err != nil {
		return fmt.Errorf("set pending rewrites: %w: %w", errs.ErrStoreWrite, err)
	}
	if err := st.Progress.SetFlow(domain.FlowRewriting); err != nil {
		return fmt.Errorf("set flow rewriting: %w: %w", errs.ErrStoreWrite, err)
	}
	return nil
}

// saveRepairBrief 按章节聚合 findings 写入 RepairBrief。
func saveRepairBrief(st *store.Store, chapter int, findings []domain.Finding, now string) error {
	kind := domain.RepairRewrite
	for _, f := range findings {
		if f.RepairKind == domain.RepairCompress {
			kind = domain.RepairCompress
			break
		}
		if f.RepairKind != "" {
			kind = f.RepairKind
		}
	}
	var reasons, rules []string
	for _, f := range findings {
		reasons = append(reasons, fmt.Sprintf("[%s] %s", f.Rule, f.Message))
		rules = append(rules, f.Rule)
	}
	brief := domain.RepairBrief{
		ID:        fmt.Sprintf("bookcheck-%s-ch%02d", time.Now().Format("20060102T150405"), chapter),
		Kind:      kind,
		Chapters:  []int{chapter},
		Reason:    strings.Join(reasons, "；"),
		Findings:  rules,
		CreatedAt: now,
	}
	if kind == domain.RepairCompress {
		brief.TargetWords = bookcheck.DefaultConfig().MaxNonFullWords
	}
	if err := st.RepairBriefs.Put(brief); err != nil {
		return fmt.Errorf("save repair brief: %w: %w", errs.ErrStoreWrite, err)
	}
	return nil
}

// hasDeferredBlocking 判断摘要里是否存在提交期延后处理的结构性阻塞项。
func hasDeferredBlocking(summary *bookcheck.Summary) bool {
	if summary == nil {
		return false
	}
	for _, f := range summary.Findings {
		if f.Blocking() && commitDeferredRules[f.Rule] {
			return true
		}
	}
	return false
}
