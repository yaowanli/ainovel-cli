package host

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/voocel/ainovel-cli/internal/domain"
	"github.com/voocel/ainovel-cli/internal/host/exp"
	storepkg "github.com/voocel/ainovel-cli/internal/store"
)

func TestOfflineVerifyAndExport(t *testing.T) {
	dir := t.TempDir()
	storeDir := filepath.Join(dir, "novel")
	st := storepkg.NewStore(storeDir)
	if err := st.Init(); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.Init(1); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.UpdatePhase(domain.PhaseWriting); err != nil {
		t.Fatal(err)
	}
	if err := st.Book.Save(domain.BookMetadata{Title: "离线测试书", Synopsis: "测试"}); err != nil {
		t.Fatal(err)
	}
	content := "第一章\n\n夜色很沉，街上只剩一个卖夜宵的摊子。"
	if err := st.Drafts.SaveFinalChapter(1, content); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.MarkChapterComplete(1, 24, "", ""); err != nil {
		t.Fatal(err)
	}

	res, err := VerifyDir(context.Background(), storeDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Report.BlockingFindings()) != 0 {
		t.Fatalf("unexpected blocking findings: %+v", res.Report.BlockingFindings())
	}
	out := filepath.Join(dir, "out.txt")
	exported, err := ExportDir(context.Background(), storeDir, exp.Options{OutPath: out, Overwrite: true})
	if err != nil {
		t.Fatal(err)
	}
	if exported.Chapters != 1 || exported.Bytes == 0 {
		t.Fatalf("unexpected export result: %+v", exported)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatalf("export file missing: %v", err)
	}
}
