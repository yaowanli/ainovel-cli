package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/voocel/ainovel-cli/internal/domain"
	"github.com/voocel/ainovel-cli/internal/flow"
	"github.com/voocel/ainovel-cli/internal/store"
)

func seedAcceptedFinalReview(t *testing.T, s *store.Store, chapter int) {
	t.Helper()
	if err := s.World.SaveReview(domain.ReviewEntry{
		Chapter:    chapter,
		Scope:      "global",
		Verdict:    "accept",
		Summary:    "全书终审通过",
		Dimensions: []domain.DimensionScore{{Dimension: "aesthetic", Score: 80, Comment: "结构自然"}},
	}); err != nil {
		t.Fatalf("seed accepted final review: %v", err)
	}
}

func commitTestChapter(t *testing.T, tool *CommitChapterTool, chapter int, title, content string) map[string]any {
	t.Helper()
	if err := tool.store.Drafts.SaveDraft(chapter, content); err != nil {
		t.Fatalf("SaveDraft(%d): %v", chapter, err)
	}
	raw, err := tool.Execute(context.Background(), writeCommitArgs(chapter, title))
	if err != nil {
		t.Fatalf("commit chapter %d: %v", chapter, err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal commit chapter %d: %v", chapter, err)
	}
	return out
}

// TestCommitLastChapterRequiresFinalReviewBeforeCompletion 钉死非分层短篇的完结终审闸：
// 末章 commit 只完成正文落盘，不能绕过 Editor 终审直接 MarkComplete；Router 必须
// 先派发全书终审，只有终审 verdict=accept 才收尾完结。
func TestCommitLastChapterRequiresFinalReviewBeforeCompletion(t *testing.T) {
	s := newBookGateStore(t, 2)
	tool := newTestCommitChapterTool(s)

	if out := commitTestChapter(t, tool, 1, "第一章", "第一章\n\n清晨的街道很安静，他沿着河边慢慢走回家。"); out["book_complete"] == true {
		t.Fatal("first chapter must not complete the book")
	}
	out := commitTestChapter(t, tool, 2, "第二章", "第二章\n\n傍晚的码头人来人往，他把旧信交到掌柜手里。")
	if out["book_complete"] == true {
		t.Fatal("last chapter commit must wait for final global review before completion")
	}
	progress, err := s.Progress.Load()
	if err != nil {
		t.Fatalf("load progress: %v", err)
	}
	if progress.Phase != domain.PhaseWriting {
		t.Fatalf("phase = %s, want writing until final review accepts", progress.Phase)
	}
	if len(progress.PendingRewrites) != 0 {
		t.Fatalf("missing final review must not enqueue rewrites, got %v", progress.PendingRewrites)
	}

	state, err := flow.LoadState(s)
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if state.AggregateRefresh == nil || state.AggregateRefresh.Kind != flow.AggregateGlobalReview ||
		state.AggregateRefresh.EndChapter != 2 || !state.AggregateRefresh.Final {
		t.Fatalf("expected final global review refresh, got %+v", state.AggregateRefresh)
	}
	if inst := flow.Route(state); inst == nil || inst.Agent != "editor" || inst.Chapter != 0 {
		t.Fatalf("expected editor final review instruction, got %+v", inst)
	}

	reviewTool := NewSaveReviewTool(s)
	args, _ := json.Marshal(map[string]any{
		"chapter": 2,
		"scope":   "global",
		"dimensions": []map[string]any{
			{"dimension": "aesthetic", "score": 82, "comment": "通读全书，结构与文风自然"},
		},
		"issues":  []map[string]any{},
		"verdict": "accept",
		"summary": "全书终审通过，可以完结。",
	})
	raw, err := reviewTool.Execute(context.Background(), args)
	if err != nil {
		t.Fatalf("save final review: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal review result: %v", err)
	}
	if payload["book_complete"] != true {
		t.Fatalf("accepted final review should complete book, got %v", payload["book_complete"])
	}
	progress, err = s.Progress.Load()
	if err != nil {
		t.Fatalf("load progress after review: %v", err)
	}
	if progress.Phase != domain.PhaseComplete {
		t.Fatalf("phase = %s, want complete after accepted final review", progress.Phase)
	}
}

// TestNonRepairableBookCheckFindingsDoNotQueueWriterRewrites 验证 contract/outline
// 级别的阻塞项不会被映射到末章反复重写：它们只留在报告里，交由 Architect/用户修订。
func TestNonRepairableBookCheckFindingsDoNotQueueWriterRewrites(t *testing.T) {
	s := newBookGateStore(t, 2)
	contents := map[int]string{
		1: "第1章\n\n深夜的街道很安静，他沿着河岸慢慢走回公寓。",
		2: "第2章\n\n清晨的码头人来人往，他把旧信交到掌柜手里。",
	}
	for ch := 1; ch <= 2; ch++ {
		if err := s.Drafts.SaveFinalChapter(ch, contents[ch]); err != nil {
			t.Fatal(err)
		}
		if err := s.Progress.MarkChapterComplete(ch, 100, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Contract.Save(domain.BookContract{
		Version: domain.BookContractVersion, TotalChapters: 99,
	}); err != nil {
		t.Fatal(err)
	}
	progress, err := s.Progress.Load()
	if err != nil {
		t.Fatal(err)
	}
	completed, err := completeWithBookCheck(s, progress)
	if err != nil {
		t.Fatalf("completeWithBookCheck should surface non-repairable findings without error: %v", err)
	}
	if completed {
		t.Fatal("book with contract_invalid must not complete")
	}
	latest, err := s.Progress.Load()
	if err != nil {
		t.Fatal(err)
	}
	if latest.Flow == domain.FlowRewriting || len(latest.PendingRewrites) != 0 {
		t.Fatalf("outline-level findings must not enqueue writer rewrites, got flow=%s pending=%v",
			latest.Flow, latest.PendingRewrites)
	}
	report, err := s.BookCheck.Load()
	if err != nil || report == nil {
		t.Fatalf("expected persisted bookcheck report: %+v err=%v", report, err)
	}
	found := false
	for _, f := range report.Findings {
		if f.Rule == "contract_invalid" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected contract_invalid finding, got %+v", report.Findings)
	}
}

// TestRewriteAfterFinalReviewInvalidatesAcceptance 钉死终审失实作废：
// 终审判 rewrite 后返工排空时，旧的末章全局审阅必须删除，否则下一次完结算式
// 会把已过期的 accept 当成新正文的终审凭证。返工后应重新等待 Router 派发终审。
func TestRewriteAfterFinalReviewInvalidatesAcceptance(t *testing.T) {
	s := newBookGateStore(t, 2)
	tool := newTestCommitChapterTool(s)
	commitTestChapter(t, tool, 1, "第一章", "第一章\n\n清晨的街道很安静，他沿着河边慢慢走回家。")
	commitTestChapter(t, tool, 2, "第二章", "第二章\n\n傍晚的码头人来人往，他把旧信交到掌柜手里。")

	reviewTool := NewSaveReviewTool(s)
	args, _ := json.Marshal(map[string]any{
		"chapter": 2,
		"scope":   "global",
		"dimensions": []map[string]any{
			{"dimension": "consistency", "score": 70, "comment": "末章有一处时间线矛盾"},
			{"dimension": "aesthetic", "score": 75, "comment": "表达需重写"},
		},
		"issues": []map[string]any{{
			"type": "consistency", "severity": "error",
			"description": "末章时间线自相矛盾", "evidence": "傍晚的码头却写着正午",
			"suggestion": "统一为傍晚", "chapters": []int{2}, "requires_change": true,
		}},
		"verdict": "rewrite",
		"summary": "末章需要重写修正时间线。",
	})
	if _, err := reviewTool.Execute(context.Background(), args); err != nil {
		t.Fatalf("save rewrite review: %v", err)
	}
	progress, _ := s.Progress.Load()
	if progress.Flow != domain.FlowRewriting || len(progress.PendingRewrites) != 1 || progress.PendingRewrites[0] != 2 {
		t.Fatalf("expected rewriting queue [2], got flow=%s pending=%v", progress.Flow, progress.PendingRewrites)
	}

	// 返工提交：正文改变并排空队列。旧终审必须作废，且不能直接完结。
	raw, err := tool.Execute(context.Background(), func() json.RawMessage {
		if err := s.Drafts.SaveDraft(2, "第二章\n\n傍晚的码头人来人往，他把旧信交到掌柜手里，转身走进暮色。"); err != nil {
			t.Fatalf("SaveDraft reworked: %v", err)
		}
		return writeCommitArgs(2, "第二章")
	}())
	if err != nil {
		t.Fatalf("rewrite commit: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal rewrite result: %v", err)
	}
	if out["book_complete"] == true {
		t.Fatal("rewritten book must not complete before a fresh final review")
	}
	progress, _ = s.Progress.Load()
	if progress.Phase != domain.PhaseWriting {
		t.Fatalf("phase = %s, want writing until re-review", progress.Phase)
	}
	review, err := s.World.LoadGlobalReview(2)
	if err != nil {
		t.Fatalf("LoadGlobalReview: %v", err)
	}
	if review != nil {
		t.Fatalf("stale final review must be invalidated after rework, got %+v", review)
	}
	state, err := flow.LoadState(s)
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if state.AggregateRefresh == nil || !state.AggregateRefresh.Final || state.AggregateRefresh.EndChapter != 2 {
		t.Fatalf("reworked book must require a fresh final review, got %+v", state.AggregateRefresh)
	}
}
