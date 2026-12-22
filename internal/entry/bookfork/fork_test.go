package bookfork

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestForkCopiesPolicyAndKeepsSource(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "meta"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(rel, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(src, rel)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, rel), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("meta/book.json", `{"title":"旧书"}`)
	write("meta/contract.json", `{"version":1,"total_chapters":10}`)
	write("meta/user_rules.json", `{"rules":[]}`)
	write("meta/progress.json", `{"phase":"complete","total_word_count":123,"completed_chapters":[1,2,3]}`)
	// 正文章节不应该被复制。
	write("chapters/01.md", "第一章正文")
	srcBefore, _ := os.ReadFile(filepath.Join(src, "meta", "book.json"))

	outline := filepath.Join(t.TempDir(), "new-outline.md")
	if err := os.WriteFile(outline, []byte("新版重写大纲"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "v2")
	res, err := Run(Options{SourceDir: src, TargetDir: dst, CopyContract: true, OutlinePath: outline})
	if err != nil {
		t.Fatal(err)
	}
	if res.Version != "v2" {
		t.Fatalf("version = %s, want v2", res.Version)
	}
	if res.SourceChapters != 3 || res.SourceWords != 123 || res.SourcePhase != "complete" {
		t.Fatalf("source milestone = %+v", res)
	}
	for _, rel := range []string{"meta/book.json", "meta/contract.json", "meta/user_rules.json", "meta/book_version.json", "prompt.md"} {
		if _, err := os.Stat(filepath.Join(dst, rel)); err != nil {
			t.Fatalf("expected inherited %s: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dst, "chapters", "01.md")); !os.IsNotExist(err) {
		t.Fatalf("new version must start with empty chapters, got err=%v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(dst, "prompt.md")); string(data) != "新版重写大纲" {
		t.Fatalf("new outline prompt = %q", data)
	}
	srcAfter, _ := os.ReadFile(filepath.Join(src, "meta", "book.json"))
	if string(srcBefore) != string(srcAfter) {
		t.Fatal("source book must not be modified")
	}
	var rec map[string]any
	data, _ := os.ReadFile(filepath.Join(dst, "meta", "book_version.json"))
	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatal(err)
	}
	if rec["version"] != "v2" || rec["source_dir"] != src {
		t.Fatalf("unexpected version record: %+v", rec)
	}

	// 再 fork 一次（不继承 contract），版本号自动递增为 v3。
	dst3 := filepath.Join(t.TempDir(), "v3")
	res3, err := Run(Options{SourceDir: dst, TargetDir: dst3, CopyContract: false})
	if err != nil {
		t.Fatal(err)
	}
	if res3.Version != "v3" {
		t.Fatalf("version = %s, want v3", res3.Version)
	}
	if _, err := os.Stat(filepath.Join(dst3, "meta", "contract.json")); !os.IsNotExist(err) {
		t.Fatalf("contract should not be copied with CopyContract=false")
	}
}

func TestForkRejectsSameOrNonEmptyTarget(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "meta"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "meta", "book.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(Options{SourceDir: src, TargetDir: src}); err == nil {
		t.Fatal("same source/target must fail")
	}
	dst := t.TempDir()
	if err := os.WriteFile(filepath.Join(dst, "x"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(Options{SourceDir: src, TargetDir: dst}); err == nil {
		t.Fatal("non-empty target must fail")
	}
}
