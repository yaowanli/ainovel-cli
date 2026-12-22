package bookcheck

import (
	"testing"

	"github.com/voocel/ainovel-cli/internal/domain"
	"github.com/voocel/ainovel-cli/internal/store"
)

func TestHardFactConflictButNotEntityPrefix(t *testing.T) {
	st := setupStore(t, 2, map[int]string{
		1: "第一章\n\n陈默今年三十五岁。陈默女儿今年六岁。",
		2: "第二章\n\n陈默今年三十八岁。",
	})
	if err := st.Contract.Save(domain.BookContract{
		Version:       domain.BookContractVersion,
		TotalChapters: 2,
		HardFacts: []domain.HardFact{
			{Entity: "陈默", Field: "年龄", Value: "35", Unit: "岁"},
			{Entity: "陈默女儿", Field: "年龄", Value: "6", Unit: "岁"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	report, err := CheckBook(st, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	var conflicts []domain.Finding
	for _, f := range report.Findings {
		if f.Rule == "hard_fact_conflict" {
			conflicts = append(conflicts, f)
		}
	}
	if len(conflicts) != 1 || len(conflicts[0].Chapters) != 1 || conflicts[0].Chapters[0] != 2 {
		t.Fatalf("expected exactly one conflict in chapter 2, got %+v", conflicts)
	}
	if conflicts[0].Severity != domain.SeverityWarning || conflicts[0].Blocking() {
		t.Fatalf("hard_fact_conflict should be warning-only: %+v", conflicts[0])
	}
}

func TestHardFactApproximateNumberNotFalseConflict(t *testing.T) {
	st := setupStore(t, 1, map[int]string{
		1: "第一章\n\n顾家明今年32岁多，还在加班。顾家明自嘲看着三十岁多的同事。",
	})
	if err := st.Contract.Save(domain.BookContract{
		Version:       domain.BookContractVersion,
		TotalChapters: 1,
		HardFacts: []domain.HardFact{
			{Entity: "顾家明", Field: "年龄", Value: "35", Unit: "岁"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	report, err := CheckBook(st, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range report.Findings {
		if f.Rule == "hard_fact_conflict" {
			t.Fatalf("approximate numbers must not trigger hard_fact_conflict: %+v", f)
		}
	}
}

func TestAllowRepeatsPatternAndMaxOccurrences(t *testing.T) {
	s1 := "第一句足够长的重复句子内容在这里出现。"
	s2 := "第二句足够长的重复句子内容在这里出现。"
	st := setupStore(t, 2, map[int]string{
		1: "第一章\n\n" + s1 + "\n\n" + s2,
		2: "第二章\n\n" + s1 + "\n\n" + s2,
	})
	if err := st.Contract.Save(domain.BookContract{
		Version:       domain.BookContractVersion,
		TotalChapters: 2,
		AllowRepeats: []domain.RepeatAllow{{
			Chapters: []int{1, 2}, Pattern: `重复句子内容`, MaxOccurrences: 1, Reason: "只允许一句复现",
		}},
	}); err != nil {
		t.Fatal(err)
	}
	report, err := CheckBook(st, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	info, errCount := 0, 0
	for _, f := range report.Findings {
		if f.Rule != "duplicate_sentence" {
			continue
		}
		switch f.Severity {
		case domain.SeverityInfo:
			info++
		case domain.SeverityError:
			errCount++
		}
	}
	if info != 1 || errCount != 1 {
		t.Fatalf("expected 1 allowed + 1 over-limit error, got info=%d error=%d findings=%+v", info, errCount, report.Findings)
	}
}

func TestAllowRepeatsExactDoesNotMatchLongerSentence(t *testing.T) {
	st := setupStore(t, 2, map[int]string{
		1: "第一章\n\n他忽然想起三年前那个没有月亮的夜晚。",
		2: "第二章\n\n他忽然想起三年前那个没有月亮的夜晚。",
	})
	if err := st.Contract.Save(domain.BookContract{
		Version:       domain.BookContractVersion,
		TotalChapters: 2,
		AllowRepeats: []domain.RepeatAllow{{
			Chapters: []int{1, 2}, Text: "那个没有月亮的夜晚", Exact: true, Reason: "精确短句",
		}},
	}); err != nil {
		t.Fatal(err)
	}
	report, err := CheckBook(st, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if !hasFinding(report.Findings, "duplicate_sentence", domain.SeverityError) {
		t.Fatalf("exact allowlist must not cover a sentence containing the phrase: %+v", report.Findings)
	}
	// 同一短语改为非 exact（短语级）后应放行。
	if err := st.Contract.Save(domain.BookContract{
		Version:       domain.BookContractVersion,
		TotalChapters: 2,
		AllowRepeats: []domain.RepeatAllow{{
			Chapters: []int{1, 2}, Text: "那个没有月亮的夜晚", Reason: "短语复现",
		}},
	}); err != nil {
		t.Fatal(err)
	}
	report, err = CheckBook(st, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if hasFinding(report.Findings, "duplicate_sentence", domain.SeverityError) {
		t.Fatalf("phrase-level allowlist should permit contained phrase: %+v", report.Findings)
	}
}

func TestAllowedLatinTermsSuppressNonCJKWarning(t *testing.T) {
	content := "第一章\n\n他盯着 AI 面板上的 CEO 批复和 bug 列表，半天没有说话。"
	st := setupStore(t, 1, map[int]string{1: content})
	report, err := CheckBook(st, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if !hasFinding(report.Findings, "text_lint_non_cjk_fragments", domain.SeverityWarning) {
		t.Fatalf("expected non_cjk warning without allowlist: %+v", report.Findings)
	}
	if err := st.Contract.Save(domain.BookContract{
		Version:           domain.BookContractVersion,
		TotalChapters:     1,
		AllowedLatinTerms: []string{"AI", "CEO", "bug"},
	}); err != nil {
		t.Fatal(err)
	}
	report, err = CheckBook(st, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if hasFinding(report.Findings, "text_lint_non_cjk_fragments", "") {
		t.Fatalf("allowed latin terms should suppress warning: %+v", report.Findings)
	}
}

func TestDramaturgyWarningsAreNonBlocking(t *testing.T) {
	st := setupStore(t, 1, map[int]string{1: "第一章\n\n他在雨里站了很久。"})
	if err := st.Contract.Save(domain.BookContract{
		Version:       domain.BookContractVersion,
		TotalChapters: 1,
		ClimaxChapter: 1,
		Scenes: []domain.ContractScene{{
			ID: "s1", OwnerChapter: 1, Summary: "对峙", Mode: domain.SceneModeFull,
			Goal: "拿到答复",
		}},
	}); err != nil {
		t.Fatal(err)
	}
	report, err := CheckBook(st, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if !hasFinding(report.Findings, "dramaturgy_scene_incomplete", domain.SeverityWarning) {
		t.Fatalf("expected dramaturgy_scene_incomplete: %+v", report.Findings)
	}
	if !hasFinding(report.Findings, "dramaturgy_climax_unclear", domain.SeverityWarning) {
		t.Fatalf("expected dramaturgy_climax_unclear: %+v", report.Findings)
	}
	if len(report.BlockingFindings()) != 0 {
		t.Fatalf("dramaturgy warnings must not block: %+v", report.BlockingFindings())
	}
}

func TestCheckChapterDefersCrossChapterDuplicates(t *testing.T) {
	st := store.NewStore(t.TempDir())
	if err := st.Init(); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.Init(2); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.UpdatePhase(domain.PhaseWriting); err != nil {
		t.Fatal(err)
	}
	dup := "他忽然想起三年前那个没有月亮的夜晚。"
	ch1 := "第一章\n\n" + dup
	if err := st.Drafts.SaveFinalChapter(1, ch1); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.MarkChapterComplete(1, CountWords(ch1), "", ""); err != nil {
		t.Fatal(err)
	}
	ch2 := "第二章\n\n" + dup
	report, err := CheckChapter(st, 2, ch2, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if hasFinding(report.Findings, "duplicate_sentence", "") || hasFinding(report.Findings, "duplicate_paragraph", "") {
		t.Fatalf("commit-time chapter check must skip cross-chapter duplicates: %+v", report.Findings)
	}
	if err := st.Drafts.SaveFinalChapter(2, ch2); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.MarkChapterComplete(2, CountWords(ch2), "", ""); err != nil {
		t.Fatal(err)
	}
	full, err := CheckBook(st, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if !hasFinding(full.Findings, "duplicate_sentence", domain.SeverityError) {
		t.Fatalf("full book check must still detect duplicate: %+v", full.Findings)
	}
}

func TestMixedTitleFormatNoLongerWarns(t *testing.T) {
	findings := checkStyle([]ChapterInput{
		{Chapter: 1, Title: "第1章 开篇", Content: "第1章 开篇\n\n夜色沉沉。"},
		{Chapter: 2, Title: "雨夜", Content: "雨夜\n\n行人各自归家。"},
	})
	for _, f := range findings {
		if f.Rule == "title_format_mixed" {
			t.Fatalf("title_format_mixed should be removed: %+v", f)
		}
	}
}
