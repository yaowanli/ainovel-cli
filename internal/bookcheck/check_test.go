package bookcheck

import (
	"os"
	"strings"
	"testing"

	"github.com/voocel/ainovel-cli/internal/domain"
	"github.com/voocel/ainovel-cli/internal/store"
)

func setupStore(t *testing.T, chapters int, contents map[int]string) *store.Store {
	t.Helper()
	st := store.NewStore(t.TempDir())
	if err := st.Init(); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.Init(chapters); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.UpdatePhase(domain.PhaseWriting); err != nil {
		t.Fatal(err)
	}
	for ch := 1; ch <= chapters; ch++ {
		content, ok := contents[ch]
		if !ok {
			content = "第" + itoa(ch) + "章\n\n夜色沉沉，行人各自归家。"
		}
		if err := st.Drafts.SaveFinalChapter(ch, content); err != nil {
			t.Fatal(err)
		}
		if err := st.Progress.MarkChapterComplete(ch, CountWords(content), "", ""); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

func hasFinding(findings []domain.Finding, rule string, sev domain.Severity) bool {
	for _, f := range findings {
		if f.Rule == rule && (sev == "" || f.Severity == sev) {
			return true
		}
	}
	return false
}

func TestExactParagraphDuplicateAcrossChapters(t *testing.T) {
	dup := "窗外的雨落在青石板上发出细密的声响，他把手中的旧信折好放进铁盒，又把铁盒推到桌角最暗的地方，转身吹灭了灯。"
	st := setupStore(t, 2, map[int]string{
		1: "第一章\n\n" + dup,
		2: "第二章\n\n" + dup,
	})
	report, err := CheckBook(st, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if !hasFinding(report.Findings, "duplicate_paragraph", domain.SeverityCritical) {
		t.Fatalf("expected duplicate_paragraph critical, got %+v", report.Findings)
	}
	if len(report.BlockingFindings()) == 0 {
		t.Fatal("duplicate paragraph must block")
	}
}

func TestShortRepeatedParagraphIgnored(t *testing.T) {
	short := "雨停了。"
	st := setupStore(t, 2, map[int]string{
		1: "第一章\n\n这是第一章独有的叙述，长度足够但不重复。" + short,
		2: "第二章\n\n这是第二章独有的叙述，内容与第一章完全不同。" + short,
	})
	report, err := CheckBook(st, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if hasFinding(report.Findings, "duplicate_paragraph", "") {
		t.Fatalf("short paragraph should not trigger duplicate_paragraph: %+v", report.Findings)
	}
}

func TestNearDuplicateParagraph(t *testing.T) {
	base := "他沿着长街慢慢往北走，路灯把影子拉得很长，每经过一户人家都能听见屋里细碎的说话声，直到钟楼敲响第十二下才在巷口停下来。老掌柜从柜台后面抬起头，把一盏昏黄的油灯往他面前推了推，低声问他要不要买最后一张去南边的车票。"
	// 修改末尾若干字，保持 8-gram Jaccard 高于阈值但非逐字重复。
	altered := strings.Replace(base, "低声问他要不要买最后一张去南边的车票。", "低声问他要不要买最后一张去北边的船票。", 1)
	st := setupStore(t, 2, map[int]string{
		1: "第一章\n\n" + base,
		2: "第二章\n\n" + altered,
	})
	report, err := CheckBook(st, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if !hasFinding(report.Findings, "near_duplicate_paragraph", domain.SeverityError) {
		t.Fatalf("expected near_duplicate_paragraph error, got %+v", report.Findings)
	}
}

func TestDuplicateSentenceAcrossChapters(t *testing.T) {
	sent := "他忽然想起三年前那个没有月亮的夜晚。"
	st := setupStore(t, 2, map[int]string{
		1: "第一章\n\n" + sent + "门外传来脚步声。",
		2: "第二章\n\n" + sent + "屋里的人都没有说话。",
	})
	report, err := CheckBook(st, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if !hasFinding(report.Findings, "duplicate_sentence", domain.SeverityError) {
		t.Fatalf("expected duplicate_sentence error, got %+v", report.Findings)
	}
}

func TestAllowRepeatsDowngradesToInfo(t *testing.T) {
	dup := "窗外的雨落在青石板上发出细密的声响，他把手中的旧信折好放进铁盒，又把铁盒推到桌角最暗的地方，转身吹灭了灯。"
	st := setupStore(t, 2, map[int]string{
		1: "第一章\n\n" + dup,
		2: "第二章\n\n" + dup,
	})
	if err := st.Contract.Save(domain.BookContract{
		Version: domain.BookContractVersion,
		AllowRepeats: []domain.RepeatAllow{{
			Chapters: []int{1, 2}, Text: dup, Exact: true, Reason: "同一段录音有意重复",
		}},
	}); err != nil {
		t.Fatal(err)
	}
	report, err := CheckBook(st, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if !hasFinding(report.Findings, "duplicate_paragraph", domain.SeverityInfo) {
		t.Fatalf("expected info downgrade, got %+v", report.Findings)
	}
	if len(report.BlockingFindings()) > 0 {
		t.Fatalf("allowed repeat must not block: %+v", report.Findings)
	}
}

func TestHygieneQuotesAndForbiddenName(t *testing.T) {
	st := setupStore(t, 1, map[int]string{
		1: "第一章\n\n他喊了一声\"别走\"，又指着「旧名」说：“我不认识你。”",
	})
	if err := st.Contract.Save(domain.BookContract{
		Version:       domain.BookContractVersion,
		TotalChapters: 1,
		Forbidden:     []string{"name:旧名"},
	}); err != nil {
		t.Fatal(err)
	}
	report, err := CheckBook(st, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range []string{"ascii_quote", "corner_quotes", "forbidden_name"} {
		if !hasFinding(report.Findings, rule, domain.SeverityCritical) {
			t.Fatalf("expected %s critical, got %+v", rule, report.Findings)
		}
	}
	if report.Stats.ASCIIQuotes == 0 {
		t.Fatal("expected ascii quote stats")
	}
}

func TestUnbalancedCurlyQuote(t *testing.T) {
	st := setupStore(t, 1, map[int]string{1: "第一章\n\n他说：“别走。"})
	report, err := CheckBook(st, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if !hasFinding(report.Findings, "unbalanced_quotes", domain.SeverityCritical) {
		t.Fatalf("expected unbalanced_quotes critical, got %+v", report.Findings)
	}
	if report.Stats.UnbalancedQuote != 1 {
		t.Fatalf("expected unbalanced stats=1, got %d", report.Stats.UnbalancedQuote)
	}
}

func TestColdOpenOverBudget(t *testing.T) {
	st := setupStore(t, 2, map[int]string{
		1: "第一章\n\n" + strings.Repeat("夜风穿过空巷，灯笼在檐下摇晃。", 140),
		2: "第二章\n\n摊牌夜的完整正本在这里展开。",
	})
	if err := st.Contract.Save(domain.BookContract{
		Version:       domain.BookContractVersion,
		TotalChapters: 2,
		Scenes: []domain.ContractScene{
			{ID: "s1", OwnerChapter: 1, Summary: "摊牌夜冷开场", Mode: domain.SceneModeColdOpen},
			{ID: "s1-full", OwnerChapter: 2, Summary: "摊牌夜正本", Mode: domain.SceneModeFull},
		},
	}); err != nil {
		t.Fatal(err)
	}
	report, err := CheckBook(st, defaultWithBudget(1500))
	if err != nil {
		t.Fatal(err)
	}
	if !hasFinding(report.Findings, "cold_open_over_budget", domain.SeverityCritical) {
		t.Fatalf("expected cold_open_over_budget, got %+v", report.Findings)
	}
	if hasFinding(report.Findings, "chapter_count", "") {
		t.Fatalf("unexpected chapter_count: %+v", report.Findings)
	}
}

func defaultWithBudget(n int) Config {
	cfg := DefaultConfig()
	cfg.MaxNonFullWords = n
	return cfg
}

func TestContractBeatAndEndingCoverage(t *testing.T) {
	st := setupStore(t, 2, map[int]string{
		1: "第一章\n\n他带着钥匙离开旧宅。",
		2: "第二章\n\n清晨时分，他终于看见天边亮起。",
	})
	if err := st.Contract.Save(domain.BookContract{
		Version:       domain.BookContractVersion,
		TotalChapters: 2,
		Beats: []domain.ContractBeat{
			{ID: "b1", Text: "拿到钥匙", OwnerChapter: 1, Keywords: []string{"钥匙", "铜锁"}},
		},
		Endings: []domain.ContractEnding{
			{ID: "e1", Text: "真正天亮", Keywords: []string{"黎明"}, Chapters: []int{2}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	report, err := CheckBook(st, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if !hasFinding(report.Findings, "beat_missing_keyword", domain.SeverityError) {
		t.Fatalf("expected beat_missing_keyword, got %+v", report.Findings)
	}
	if !hasFinding(report.Findings, "ending_missing", domain.SeverityError) {
		t.Fatalf("expected ending_missing, got %+v", report.Findings)
	}
}

func TestChapterRecordDriftDetected(t *testing.T) {
	st := setupStore(t, 1, map[int]string{1: "第一章\n\n第一版正文在这里。"})
	if _, err := st.ChapterRecords.Accept(1, domain.ChapterOriginGenerated, "第一章\n\n第一版正文在这里。", domain.ChapterFacts{}, domain.StyleDelta{}); err != nil {
		t.Fatal(err)
	}
	if err := st.Drafts.SaveFinalChapter(1, "第一章\n\n第二版正文被外部手改了。"); err != nil {
		t.Fatal(err)
	}
	report, err := CheckBook(st, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if !hasFinding(report.Findings, "chapter_record_drift", domain.SeverityCritical) {
		t.Fatalf("expected chapter_record_drift critical, got %+v", report.Findings)
	}
}

func TestCheckChapterOnlyReportsTargetChapter(t *testing.T) {
	st := setupStore(t, 2, map[int]string{
		1: "第一章\n\n“好。”",
		2: "第二章\n\n“行。”",
	})
	report, err := CheckChapter(st, 3, "第三章\n\n他说:\"ok\"，\"你好\"。", DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if !hasFinding(report.Findings, "ascii_quote", domain.SeverityCritical) {
		t.Fatalf("expected ascii_quote for target chapter, got %+v", report.Findings)
	}
	for _, f := range report.Findings {
		for _, ch := range f.Chapters {
			if ch != 3 {
				t.Fatalf("CheckChapter must not report other chapter %d: %+v", ch, f)
			}
		}
	}
}

func TestMarkdownReport(t *testing.T) {
	st := setupStore(t, 1, map[int]string{1: "第一章\n\n他说:\"好\"。"})
	report, err := CheckBook(st, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	md := Markdown(report)
	if !strings.Contains(md, "ascii_quote") || !strings.Contains(md, "阻塞项") {
		t.Fatalf("unexpected markdown:\n%s", md)
	}
}

func TestLongExactDuplicateNotReportedAsNearDuplicate(t *testing.T) {
	dup := "窗外的雨落在青石板上发出细密的声响，他把手中的旧信折好放进铁盒，又把铁盒推到桌角最暗的地方，转身吹灭了灯。巷子尽头传来更夫的梆子声，一下一下敲在潮湿的夜色里，像有人隔着很多年还在数着同一笔旧账，迟迟不肯停手，也不肯放过谁。"
	if len([]rune(normalizeKeepAlnum(dup))) < 80 {
		t.Fatalf("fixture too short: %d", len([]rune(normalizeKeepAlnum(dup))))
	}
	st := setupStore(t, 2, map[int]string{
		1: "第一章\n\n" + dup,
		2: "第二章\n\n" + dup,
	})
	report, err := CheckBook(st, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if !hasFinding(report.Findings, "duplicate_paragraph", domain.SeverityCritical) {
		t.Fatalf("expected duplicate_paragraph, got %+v", report.Findings)
	}
	if hasFinding(report.Findings, "near_duplicate_paragraph", "") {
		t.Fatalf("exact duplicate must not also be near_duplicate: %+v", report.Findings)
	}
}

func TestChapterRecordDigestMismatchReportsDriftAndSyncHint(t *testing.T) {
	st := setupStore(t, 1, map[int]string{1: "第一章\n\n当前正文。"})
	if _, err := st.ChapterRecords.Accept(1, domain.ChapterOriginGenerated, "第一章\n\n当前正文。", domain.ChapterFacts{
		Title: "第一章", Summary: "摘要", KeyEvents: []string{"事件"},
	}, domain.StyleDelta{}); err != nil {
		t.Fatal(err)
	}
	// 直接破坏记录文件里的 content_sha256，模拟旧版本留下的损坏接纳记录。
	path := st.Dir() + "/" + store.ChapterRecordPath(1)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tampered := strings.Replace(string(raw), "\"content_sha256\": \"", "\"content_sha256\": \"deadbeef", 1)
	if tampered == string(raw) {
		t.Fatalf("unexpected record json: %s", raw)
	}
	if err := os.WriteFile(path, []byte(tampered), 0o644); err != nil {
		t.Fatal(err)
	}
	report, err := CheckBook(st, DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range report.Findings {
		if f.Rule == "chapter_record_drift" && f.Blocking() && strings.Contains(f.Message, "/sync") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected chapter_record_drift with /sync hint, got %+v", report.Findings)
	}
}
