package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/voocel/ainovel-cli/internal/domain"
)

func TestCompletionClearsStaleBriefsAndClampsCurrentChapter(t *testing.T) {
	s := newBookGateStore(t, 2)
	tool := newTestCommitChapterTool(s)
	if err := s.Drafts.SaveDraft(1, "第一章\n\n清晨的街道很安静，他沿着河边慢慢走回家。"); err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(context.Background(), writeCommitArgs(1, "第一章")); err != nil {
		t.Fatal(err)
	}
	if err := s.RepairBriefs.Put(domain.RepairBrief{
		ID: "stale", Kind: domain.RepairRewrite, Chapters: []int{1, 2}, Reason: "旧简报", CreatedAt: "2026-01-01T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	seedAcceptedFinalReview(t, s, 2)
	if err := s.Drafts.SaveDraft(2, "第二章\n\n傍晚的码头人来人往，他把旧信交到掌柜手里。"); err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(context.Background(), writeCommitArgs(2, "第二章")); err != nil {
		t.Fatal(err)
	}
	progress, err := s.Progress.Load()
	if err != nil {
		t.Fatal(err)
	}
	if progress.Phase != domain.PhaseComplete {
		t.Fatalf("phase = %s, want complete", progress.Phase)
	}
	if progress.CurrentChapter != 2 {
		t.Fatalf("current_chapter = %d, want clamped to 2", progress.CurrentChapter)
	}
	briefs, err := s.RepairBriefs.LoadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(briefs) != 0 {
		t.Fatalf("stale briefs must be cleared on completion: %+v", briefs)
	}
}

func TestBlockedCompletionPrunesBriefsNotInQueue(t *testing.T) {
	s := newBookGateStore(t, 2)
	dup := "窗外的雨落在青石板上发出细密的声响，他把手中的旧信折好放进铁盒，又把铁盒推到桌角最暗的地方，转身吹灭了灯。"
	tool := newTestCommitChapterTool(s)
	if err := s.Drafts.SaveDraft(1, "第一章\n\n"+dup); err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(context.Background(), writeCommitArgs(1, "第一章")); err != nil {
		t.Fatal(err)
	}
	if err := s.RepairBriefs.Put(domain.RepairBrief{
		ID: "stale-ch1", Kind: domain.RepairRewrite, Chapters: []int{1}, Reason: "旧简报", CreatedAt: "2026-01-01T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Drafts.SaveDraft(2, "第二章\n\n"+dup); err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(context.Background(), writeCommitArgs(2, "第二章")); err != nil {
		t.Fatal(err)
	}
	briefs, err := s.RepairBriefs.LoadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(briefs) != 1 {
		t.Fatalf("expected only owner chapter brief, got %+v", briefs)
	}
	if _, ok := briefs[2]; !ok {
		t.Fatalf("expected brief for owner chapter 2, got %+v", briefs)
	}
}

func TestSaveDramaturgyToolWritesReportWithoutGate(t *testing.T) {
	s := newBookGateStore(t, 1)
	tool := NewSaveDramaturgyTool(s)
	args, _ := json.Marshal(map[string]any{
		"scope": "global", "chapter": 1, "verdict": "warning",
		"summary": "高潮章有选择但代价偏弱",
		"scenes": []any{map[string]any{
			"scene_id": "s1", "verdict": "pass", "evidence": "他当场签了字", "suggestion": "",
		}},
		"climax": map[string]any{
			"chapter": 1, "choice_present": true, "cost_present": false,
			"verdict": "warning", "evidence": "签字后没有写代价", "suggestion": "补一句股权清零",
		},
	})
	out, err := tool.Execute(context.Background(), args)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(out, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["blocking"] != false {
		t.Fatalf("dramaturgy report must be non-blocking: %s", out)
	}
	review, err := s.BookCheck.LoadDramaturgy()
	if err != nil || review == nil {
		t.Fatalf("expected persisted dramaturgy review: review=%+v err=%v", review, err)
	}
	if review.Verdict != "warning" || review.Climax == nil || review.Climax.CostPresent {
		t.Fatalf("unexpected review: %+v", review)
	}
	progress, err := s.Progress.Load()
	if err != nil {
		t.Fatal(err)
	}
	if progress.Flow == domain.FlowRewriting || len(progress.PendingRewrites) != 0 {
		t.Fatalf("dramaturgy report must not enqueue rewrites: flow=%s pending=%v", progress.Flow, progress.PendingRewrites)
	}
}
