package host

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/voocel/ainovel-cli/internal/domain"
	storepkg "github.com/voocel/ainovel-cli/internal/store"
)

func newVerifyStore(t *testing.T) *storepkg.Store {
	t.Helper()
	st := storepkg.NewStore(t.TempDir())
	if err := st.Init(); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.Init(1); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.UpdatePhase(domain.PhaseWriting); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestVerifyDetectsHandEditDriftAndBlocksExport(t *testing.T) {
	st := newVerifyStore(t)
	oldContent := "第一章\n\n旧版正文内容。"
	if err := st.Drafts.SaveFinalChapter(1, oldContent); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ChapterRecords.Accept(1, domain.ChapterOriginGenerated, oldContent, domain.ChapterFacts{
		Title: "第一章", Summary: "摘要", KeyEvents: []string{"事件"},
	}, domain.StyleDelta{}); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.MarkChapterComplete(1, 100, "", ""); err != nil {
		t.Fatal(err)
	}
	// 模拟用户绕过引擎手改终稿正文。
	if err := st.Drafts.SaveFinalChapter(1, "第一章\n\n新版正文被手改了。"); err != nil {
		t.Fatal(err)
	}

	h := &Host{store: st}
	res, err := h.Verify(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Drifted) != 1 || res.Drifted[0] != 1 {
		t.Fatalf("drifted = %v, want [1]", res.Drifted)
	}
	found := false
	for _, f := range res.Report.Findings {
		if f.Rule == "chapter_record_drift" && f.Blocking() {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected chapter_record_drift blocking finding: %+v", res.Report.Findings)
	}
	for _, name := range []string{"bookcheck.json", "bookcheck.md"} {
		if _, err := os.Stat(filepath.Join(st.Dir(), "meta", name)); err != nil {
			t.Fatalf("expected meta/%s: %v", name, err)
		}
	}
	if err := h.verifyForExport(context.Background(), false); err == nil || !strings.Contains(err.Error(), "/sync") {
		t.Fatalf("expected export rejection with /sync hint, got %v", err)
	}
	if err := h.verifyForExport(context.Background(), true); err != nil {
		t.Fatalf("force export should bypass gate: %v", err)
	}
}

func TestVerifyBlocksExportOnTextHygiene(t *testing.T) {
	st := newVerifyStore(t)
	if err := st.Drafts.SaveFinalChapter(1, "第一章\n\n他喊了一声\"别走\"。"); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.MarkChapterComplete(1, 100, "", ""); err != nil {
		t.Fatal(err)
	}
	h := &Host{store: st}
	if err := h.verifyForExport(context.Background(), false); err == nil || !strings.Contains(err.Error(), "ascii_quote") {
		t.Fatalf("expected ascii_quote export rejection, got %v", err)
	}
	if err := h.verifyForExport(context.Background(), true); err != nil {
		t.Fatalf("force export should bypass blocking findings: %v", err)
	}
}
