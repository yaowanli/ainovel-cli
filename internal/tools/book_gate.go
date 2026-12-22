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
	// 完结终审闸：非分层书（短/中篇）在写完末章后必须有一次针对末章、
	// verdict=accept 的全局审阅，避免"周期审阅只覆盖到 5/10/… 章，末章与全书结构
	// 从未被 Editor 看过"就自动完结。缺少终审时这里不报错、只返回未完结，
	// Router 会据 store 事实派发 Editor 做全书终审；accept 后由 save_review 收尾。
	missingFinal, err := nonLayeredFinalReviewMissing(st, progress)
	if err != nil {
		return false, fmt.Errorf("检查完结终审: %w: %w", errs.ErrStoreRead, err)
	}
	if missingFinal {
		return false, nil
	}
	if err := st.Progress.MarkComplete(); err != nil {
		return false, fmt.Errorf("mark book complete: %w: %w", errs.ErrStoreWrite, err)
	}
	// 完结是验收终点：清空返工期残留的 RepairBrief，避免下一本书或 reopen
	// 误读到已解决的旧简报（current_chapter 的钳制在 MarkComplete 内完成）。
	if err := st.RepairBriefs.ClearAll(); err != nil {
		slog.Warn("清理完结后 RepairBrief 失败", "module", "tools", "err", err)
	}
	return true, nil
}

// nonLayeredFinalReviewMissing 判断非分层书是否缺少完结终审。
//   - 分层书由收官卷末弧评审/卷摘要等收尾三连把关，不走该闸；
//   - ReopenedFromComplete 是用户显式发起并指定章节的重开返工，保留既有
//     "返工队列排空即重新完结"约定，不强制追加一次终审；
//   - 未写满约定章数或仍有待返工章节时不触发（终审在全部写完之后才要求）。
func nonLayeredFinalReviewMissing(st *store.Store, progress *domain.Progress) (bool, error) {
	if progress == nil || progress.Layered || progress.ReopenedFromComplete {
		return false, nil
	}
	if progress.TotalChapters <= 0 || len(progress.CompletedChapters) < progress.TotalChapters {
		return false, nil
	}
	last := progress.LatestCompleted()
	if last <= 0 {
		return false, nil
	}
	accepted, err := st.World.HasAcceptedGlobalReview(last)
	if err != nil {
		return false, err
	}
	return !accepted, nil
}

// duplicateFindingRules 是跨章重复类 finding。一对重复章只指定一个 owner 去改：
// 优先改章号更大的那一章（保留更早建立的正文），避免两章同时入队互相返工。
var duplicateFindingRules = map[string]bool{
	"duplicate_paragraph":      true,
	"near_duplicate_paragraph": true,
	"duplicate_sentence":       true,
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
		// 大纲/契约级 finding 不是 Writer 能改的正文问题：入队只会反复重写末章。
		// 保留在 BookCheck 报告与错误消息里，由 Architect/用户通过 contract 修订处理。
		if f.RepairKind == domain.RepairOutlineChange {
			continue
		}
		chs := assignedRepairChapters(f, completed, lastChapter)
		for _, ch := range chs {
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
		brief := buildRepairBrief(ch, byChapter[ch], now, cfg)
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
	// 清理不再出现在队列中的过期 brief（历史遗留的已解决章节不能继续挂载）。
	if err := st.RepairBriefs.Prune(queue); err != nil {
		return fmt.Errorf("prune repair briefs: %w: %w", errs.ErrStoreWrite, err)
	}
	if err := st.Progress.SetFlow(domain.FlowRewriting); err != nil {
		return fmt.Errorf("set flow rewriting: %w: %w", errs.ErrStoreWrite, err)
	}
	return nil
}

// assignedRepairChapters 决定一条 finding 应该指派给哪些已完成章节返工。
//   - 跨章重复：只指派章号最大的一个 owner，其余章作为 RepairDetail 的对端信息；
//   - 无章号（如 chapter_count）：落到末章，保证队列非空；
//   - 其他：f.Chapters 中已完成的章节；未完成章映射到末章。
func assignedRepairChapters(f domain.Finding, completed map[int]struct{}, lastChapter int) []int {
	if duplicateFindingRules[f.Rule] && len(f.Chapters) > 1 {
		owner := 0
		var existing []int
		for _, ch := range f.Chapters {
			if _, ok := completed[ch]; !ok {
				continue
			}
			existing = append(existing, ch)
			if ch > owner {
				owner = ch
			}
		}
		if owner > 0 {
			return []int{owner}
		}
		if lastChapter > 0 {
			return []int{lastChapter}
		}
		return nil
	}
	chs := f.Chapters
	if len(chs) == 0 {
		if lastChapter > 0 {
			return []int{lastChapter}
		}
		return nil
	}
	var out []int
	for _, ch := range chs {
		if _, ok := completed[ch]; !ok {
			if lastChapter > 0 {
				ch = lastChapter
			} else {
				continue
			}
		}
		if !slices.Contains(out, ch) {
			out = append(out, ch)
		}
	}
	return out
}

// enqueueDeferredBookFindings 把提交期不阻塞、需整章返工的结构性 finding
// 转成 RepairBrief + PendingRewrites，供 FlowRewriting 消费。
// 目前跨章重复已统一延后到完结门禁，此入口保留给未来需要增量延后的规则。
func enqueueDeferredBookFindings(st *store.Store, summary *bookcheck.Summary, progress *domain.Progress) error {
	if summary == nil || progress == nil || len(progress.CompletedChapters) == 0 {
		return nil
	}
	completed := make(map[int]struct{}, len(progress.CompletedChapters))
	for _, ch := range progress.CompletedChapters {
		completed[ch] = struct{}{}
	}
	lastChapter := progress.LatestCompleted()
	byChapter := make(map[int][]domain.Finding)
	for _, f := range summary.Findings {
		if !f.Blocking() || !commitDeferredRules[f.Rule] {
			continue
		}
		for _, ch := range assignedRepairChapters(f, completed, lastChapter) {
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
	if err := st.RepairBriefs.Prune(queue); err != nil {
		return fmt.Errorf("prune repair briefs: %w: %w", errs.ErrStoreWrite, err)
	}
	if err := st.Progress.SetFlow(domain.FlowRewriting); err != nil {
		return fmt.Errorf("set flow rewriting: %w: %w", errs.ErrStoreWrite, err)
	}
	return nil
}

// saveRepairBrief 按章节聚合 findings 写入 RepairBrief。
func saveRepairBrief(st *store.Store, chapter int, findings []domain.Finding, now string) error {
	brief := buildRepairBrief(chapter, findings, now, bookcheck.DefaultConfig())
	if err := st.RepairBriefs.Put(brief); err != nil {
		return fmt.Errorf("save repair brief: %w: %w", errs.ErrStoreWrite, err)
	}
	return nil
}

// buildRepairBrief 把一组 findings 转成 Writer 可定点执行的返工简报：
// Reason 里带重复句原文与对端章号，Details 里给出结构化证据与建议修改章节。
func buildRepairBrief(chapter int, findings []domain.Finding, now string, cfg bookcheck.Config) domain.RepairBrief {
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
	var details []domain.RepairDetail
	for _, f := range findings {
		rules = append(rules, f.Rule)
		others := make([]int, 0, len(f.Chapters))
		for _, ch := range f.Chapters {
			if ch != chapter {
				others = append(others, ch)
			}
		}
		sort.Ints(others)
		desc := fmt.Sprintf("[%s] %s", f.Rule, f.Message)
		detail := domain.RepairDetail{Rule: f.Rule, Evidence: f.Evidence, Message: f.Message, OtherChapters: others}
		if len(others) > 0 && duplicateFindingRules[f.Rule] {
			desc += fmt.Sprintf("；对端第 %s 章；证据：%s", joinChapterList(others), f.Evidence)
			detail.Suggested = fmt.Sprintf("只修改本章（第 %d 章），保留第 %s 章原文；证据：%s", chapter, joinChapterList(others), f.Evidence)
		}
		reasons = append(reasons, desc)
		details = append(details, detail)
	}
	brief := domain.RepairBrief{
		ID:        fmt.Sprintf("bookcheck-%s-ch%02d", time.Now().Format("20060102T150405"), chapter),
		Kind:      kind,
		Chapters:  []int{chapter},
		Reason:    strings.Join(reasons, "；"),
		Findings:  rules,
		Details:   details,
		CreatedAt: now,
	}
	if kind == domain.RepairCompress {
		brief.TargetWords = cfg.MaxNonFullWords
	}
	return brief
}

func joinChapterList(chs []int) string {
	parts := make([]string, len(chs))
	for i, ch := range chs {
		parts[i] = fmt.Sprintf("%d", ch)
	}
	return strings.Join(parts, "、")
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
