package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/voocel/ainovel-cli/internal/domain"
	"github.com/voocel/ainovel-cli/internal/errs"
	"github.com/voocel/ainovel-cli/internal/store"
)

func writeCommitArgs(chapter int, title string) json.RawMessage {
	data, _ := json.Marshal(map[string]any{
		"chapter": chapter, "title": title, "summary": title + "摘要",
		"characters": []string{"主角"}, "key_events": []string{"推进事件"},
		"timeline_events": []any{}, "foreshadow_updates": []any{},
		"relationship_changes": []any{}, "state_changes": []any{}, "cast_intros": []any{},
		"hook_type": "crisis", "dominant_strand": "quest",
	})
	return data
}

func newBookGateStore(t *testing.T, total int) *store.Store {
	t.Helper()
	s := store.NewStore(t.TempDir())
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	if err := s.Progress.Init(total); err != nil {
		t.Fatal(err)
	}
	if err := s.Progress.UpdatePhase(domain.PhaseWriting); err != nil {
		t.Fatal(err)
	}
	entries := make([]domain.OutlineEntry, 0, total)
	for i := 1; i <= total; i++ {
		entries = append(entries, domain.OutlineEntry{Chapter: i, Title: "第" + itoaTool(i) + "章", CoreEvent: "推进"})
	}
	if err := s.Outline.SaveOutline(entries); err != nil {
		t.Fatal(err)
	}
	return s
}

func itoaTool(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestCommitChapterBlocksTextHygiene(t *testing.T) {
	s := newBookGateStore(t, 1)
	if err := s.Drafts.SaveDraft(1, "第一章\n\n他喊了一声\"别走\"，转身离开。"); err != nil {
		t.Fatal(err)
	}
	_, err := newTestCommitChapterTool(s).Execute(context.Background(), writeCommitArgs(1, "第一章"))
	if err == nil || !strings.Contains(err.Error(), "ascii_quote") {
		t.Fatalf("expected ascii_quote commit block, got %v", err)
	}
	if !errorsIs(err, errs.ErrToolPrecondition) {
		t.Fatalf("expected ErrToolPrecondition, got %v", err)
	}
	if pending, _ := s.Signals.LoadPendingCommit(); pending != nil {
		t.Fatalf("blocked commit must not create pending: %+v", pending)
	}
}

func errorsIs(err, target error) bool {
	type unwrapper interface{ Unwrap() error }
	for err != nil {
		if err == target {
			return true
		}
		u, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func TestCommitChapterRejectsUnownedSceneClaim(t *testing.T) {
	s := newBookGateStore(t, 2)
	if err := s.Contract.Save(domain.BookContract{
		Version:       domain.BookContractVersion,
		TotalChapters: 2,
		Scenes: []domain.ContractScene{
			{ID: "s1", OwnerChapter: 1, Summary: "摊牌夜", Mode: domain.SceneModeFull},
			{ID: "s2", OwnerChapter: 2, Summary: "接头", Mode: domain.SceneModeFull},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Drafts.SaveDraft(1, "第一章\n\n他推门而入。"); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]any{
		"chapter": 1, "title": "第一章", "summary": "摘要",
		"characters": []string{"主角"}, "key_events": []string{"事件"},
		"scene_ids": []string{"s2"},
	})
	_, err := newTestCommitChapterTool(s).Execute(context.Background(), args)
	if err == nil || !strings.Contains(err.Error(), "owner") {
		t.Fatalf("expected owner mismatch rejection, got %v", err)
	}
}

func TestCommitDoesNotEnqueueCrossChapterDuplicateEarly(t *testing.T) {
	s := newBookGateStore(t, 3)
	dup := "窗外的雨落在青石板上发出细密的声响，他把手中的旧信折好放进铁盒，又把铁盒推到桌角最暗的地方，转身吹灭了灯。"
	if err := s.Drafts.SaveDraft(1, "第一章\n\n"+dup); err != nil {
		t.Fatal(err)
	}
	tool := newTestCommitChapterTool(s)
	if _, err := tool.Execute(context.Background(), writeCommitArgs(1, "第一章")); err != nil {
		t.Fatalf("commit chapter 1: %v", err)
	}
	if err := s.Drafts.SaveDraft(2, "第二章\n\n"+dup); err != nil {
		t.Fatal(err)
	}
	out, err := tool.Execute(context.Background(), writeCommitArgs(2, "第二章"))
	if err != nil {
		t.Fatalf("duplicate should be deferred, not block commit: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(out, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["book_check"] == nil {
		t.Fatalf("commit output should include book_check summary: %s", out)
	}
	progress, err := s.Progress.Load()
	if err != nil {
		t.Fatal(err)
	}
	if progress.Flow == domain.FlowRewriting || len(progress.PendingRewrites) != 0 {
		t.Fatalf("cross-chapter duplicate must wait for completion gate, got flow=%s pending=%v",
			progress.Flow, progress.PendingRewrites)
	}
	if brief, _ := s.RepairBriefs.Load(2); brief != nil {
		t.Fatalf("no repair brief should be created before completion: %+v", brief)
	}
}

func TestCompletionBlockedByBookCheckDoesNotMarkComplete(t *testing.T) {
	s := newBookGateStore(t, 2)
	dup := "窗外的雨落在青石板上发出细密的声响，他把手中的旧信折好放进铁盒，又把铁盒推到桌角最暗的地方，转身吹灭了灯。"
	if err := s.Drafts.SaveDraft(1, "第一章\n\n"+dup); err != nil {
		t.Fatal(err)
	}
	tool := newTestCommitChapterTool(s)
	if _, err := tool.Execute(context.Background(), writeCommitArgs(1, "第一章")); err != nil {
		t.Fatalf("commit chapter 1: %v", err)
	}
	if err := s.Drafts.SaveDraft(2, "第二章\n\n"+dup); err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(context.Background(), writeCommitArgs(2, "第二章")); err != nil {
		t.Fatalf("commit chapter 2: %v", err)
	}
	progress, err := s.Progress.Load()
	if err != nil {
		t.Fatal(err)
	}
	if progress.Phase == domain.PhaseComplete {
		t.Fatal("book with blocking BookCheck findings must not be marked complete")
	}
	if progress.Flow != domain.FlowRewriting || len(progress.PendingRewrites) != 1 || progress.PendingRewrites[0] != 2 {
		t.Fatalf("expected single-owner rewriting queue [2], got flow=%s pending=%v", progress.Flow, progress.PendingRewrites)
	}
	brief, err := s.RepairBriefs.Load(2)
	if err != nil || brief == nil {
		t.Fatalf("expected repair brief for owner chapter 2, brief=%+v err=%v", brief, err)
	}
	if len(brief.Details) == 0 || brief.Details[0].Evidence == "" {
		t.Fatalf("repair brief must carry duplicate sentence evidence: %+v", brief)
	}
	if len(brief.Details[0].OtherChapters) != 1 || brief.Details[0].OtherChapters[0] != 1 {
		t.Fatalf("repair brief must carry other chapter: %+v", brief.Details[0])
	}
	if brief.Details[0].Suggested == "" {
		t.Fatalf("repair brief must carry suggested action: %+v", brief.Details[0])
	}
	report, err := s.BookCheck.Load()
	if err != nil || report == nil {
		t.Fatalf("expected persisted meta/bookcheck.json, report=%+v err=%v", report, err)
	}
	if len(report.BlockingFindings()) == 0 {
		t.Fatalf("expected blocking findings in report: %+v", report)
	}
}

func TestPlanChapterRejectsContractOwnershipMismatch(t *testing.T) {
	s := newBookGateStore(t, 2)
	if err := s.Contract.Save(domain.BookContract{
		Version:       domain.BookContractVersion,
		TotalChapters: 2,
		Beats: []domain.ContractBeat{
			{ID: "b1", Text: "拿到钥匙", OwnerChapter: 1, Keywords: []string{"钥匙"}},
			{ID: "b2", Text: "离开旧宅", OwnerChapter: 2, Keywords: []string{"旧宅"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	tool := NewPlanChapterTool(s)
	base := map[string]any{
		"chapter": 1, "title": "第一章", "goal": "推进", "conflict": "冲突", "hook": "钩子",
	}
	// 缺少本章拥有的 b1。
	args, _ := json.Marshal(base)
	if _, err := tool.Execute(context.Background(), args); err == nil || !strings.Contains(err.Error(), "beat_ids") {
		t.Fatalf("expected missing beat_ids rejection, got %v", err)
	}
	// 声明第 2 章拥有的 b2。
	base["beat_ids"] = []string{"b2"}
	args, _ = json.Marshal(base)
	if _, err := tool.Execute(context.Background(), args); err == nil || !strings.Contains(err.Error(), "owner") {
		t.Fatalf("expected owner mismatch rejection, got %v", err)
	}
	// 正确声明。
	base["beat_ids"] = []string{"b1"}
	args, _ = json.Marshal(base)
	if _, err := tool.Execute(context.Background(), args); err != nil {
		t.Fatalf("valid plan should pass: %v", err)
	}
}

func TestAuditFoundationRequiresContractForWriting(t *testing.T) {
	s := completeShortFoundation(t)
	fingerprint, err := s.FoundationFingerprint()
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]any{
		"fingerprint": fingerprint, "ready": true, "summary": "通过", "issues": []any{},
	})
	if _, err := NewAuditFoundationTool(s).Execute(context.Background(), args); err == nil || !strings.Contains(err.Error(), "contract") {
		t.Fatalf("new book without contract must be refused, got %v", err)
	}
	if p, _ := s.Progress.Load(); p.Phase == domain.PhaseWriting {
		t.Fatal("must not enter writing without contract")
	}
}

func TestCompleteDriftRequiresSyncInsteadOfRewrite(t *testing.T) {
	s := newBookGateStore(t, 1)
	oldContent := "第一章\n\n用户即将修改的旧正文。"
	if err := s.Drafts.SaveFinalChapter(1, oldContent); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChapterRecords.Accept(1, domain.ChapterOriginGenerated, oldContent, domain.ChapterFacts{
		Title: "第一章", Summary: "摘要", KeyEvents: []string{"事件"},
	}, domain.StyleDelta{}); err != nil {
		t.Fatal(err)
	}
	if err := s.Progress.MarkChapterComplete(1, 100, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Drafts.SaveFinalChapter(1, "第一章\n\n用户手动修改后的正文。"); err != nil {
		t.Fatal(err)
	}
	progress, err := s.Progress.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := completeWithBookCheck(s, progress); err == nil || !strings.Contains(err.Error(), "/sync") {
		t.Fatalf("expected /sync rejection, got %v", err)
	}
	latest, err := s.Progress.Load()
	if err != nil {
		t.Fatal(err)
	}
	if latest.Phase == domain.PhaseComplete {
		t.Fatal("drifted book must not be marked complete")
	}
	if len(latest.PendingRewrites) != 0 {
		t.Fatalf("drift must not enqueue rewrite: %v", latest.PendingRewrites)
	}
}
