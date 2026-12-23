package compliance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/voocel/ainovel-cli/internal/domain"
	"github.com/voocel/ainovel-cli/internal/store"
)

func setupStore(t *testing.T, content string) *store.Store {
	t.Helper()
	st := store.NewStore(t.TempDir())
	if err := st.Init(); err != nil {
		t.Fatal(err)
	}
	if err := st.Book.Save(domain.BookMetadata{
		Title:    "测试书",
		Synopsis: "一个足够长的简介，用来测试投稿合规自检不会因为简介过短产生额外警告，并且描述清楚主线冲突与人物目标。",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.Init(1); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.UpdatePhase(domain.PhaseWriting); err != nil {
		t.Fatal(err)
	}
	if err := st.Drafts.SaveFinalChapter(1, content); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.MarkChapterComplete(1, len([]rune(content)), "", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.UpdatePhase(domain.PhaseComplete); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestComplianceBlocksSelfHarmAndSavesReport(t *testing.T) {
	st := setupStore(t, "第一章\n\n他站在桥上，想了很久，最后选择跳河结束这一切。")
	report, err := Check(st, "测试平台")
	if err != nil {
		t.Fatal(err)
	}
	if report.Verdict != "block" || report.Summary.Errors == 0 {
		t.Fatalf("expected block report with errors, got %+v", report)
	}
	found := false
	for _, f := range report.Findings {
		if f.Rule == "suicide_self_harm" && len(f.Chapters) == 1 && f.Chapters[0] == 1 {
			found = true
			if !strings.Contains(f.Evidence, "跳河") {
				t.Fatalf("evidence should contain risky term snippet, got %q", f.Evidence)
			}
		}
	}
	if !found {
		t.Fatalf("expected suicide_self_harm finding on chapter 1: %+v", report.Findings)
	}
	if err := SaveReport(st, report); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"compliance.json", "compliance.md"} {
		if _, err := os.Stat(filepath.Join(st.Dir(), "meta", name)); err != nil {
			t.Fatalf("expected meta/%s: %v", name, err)
		}
	}
	loaded, err := LoadReport(st)
	if err != nil || loaded == nil || loaded.Verdict != "block" {
		t.Fatalf("load report: %+v err=%v", loaded, err)
	}
}

func TestCompliancePassesCleanBook(t *testing.T) {
	st := setupStore(t, "第一章\n\n清晨的街道很安静，他沿着河边慢慢走回家，心里想着明天的工作安排。")
	report, err := Check(st, "")
	if err != nil {
		t.Fatal(err)
	}
	if report.Verdict == "block" || report.Summary.Errors != 0 {
		t.Fatalf("clean book should not block, got %+v", report)
	}
	if report.Summary.Warnings == 0 {
		t.Fatalf("short test book should at least warn word count, got %+v", report)
	}
}

func TestSubmissionFailureHistory(t *testing.T) {
	st := setupStore(t, "第一章\n\n普通正文。")
	if _, err := RecordFailure(st, "某平台", "存在敏感词"); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordFailure(st, "某平台", "简介不符合要求"); err != nil {
		t.Fatal(err)
	}
	hist, err := LoadFailures(st)
	if err != nil || len(hist) != 2 {
		t.Fatalf("history = %+v err=%v", hist, err)
	}
	if hist[0].Note != "存在敏感词" || hist[1].Platform != "某平台" {
		t.Fatalf("unexpected history: %+v", hist)
	}
}

func TestCompareTracksNewAndResolvedRisks(t *testing.T) {
	prev := &Report{Verdict: "block", Findings: []Finding{
		{Category: "self_harm", Rule: "suicide_self_harm", Severity: SeverityError, Chapters: []int{1}, Message: "a"},
		{Category: "advertising", Rule: "phone_number", Severity: SeverityWarning, Chapters: []int{2}, Message: "b"},
	}}
	cur := &Report{Verdict: "warning", Findings: []Finding{
		{Category: "advertising", Rule: "phone_number", Severity: SeverityWarning, Chapters: []int{2}, Message: "b"},
		{Category: "violence", Rule: "gore_violence", Severity: SeverityError, Chapters: []int{3}, Message: "c"},
	}}
	cmp := Compare(prev, cur)
	if cmp == nil || len(cmp.New) != 1 || len(cmp.Resolved) != 1 || cmp.Unchanged != 1 || cmp.Remaining != 2 {
		t.Fatalf("unexpected comparison: %+v", cmp)
	}
	if cmp.New[0].Rule != "gore_violence" || cmp.Resolved[0].Rule != "suicide_self_harm" {
		t.Fatalf("unexpected diff rules: %+v", cmp)
	}
}
