package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/voocel/ainovel-cli/internal/domain"
	storepkg "github.com/voocel/ainovel-cli/internal/store"
)

func TestFeatureRoutesListChaptersAndDiagnose(t *testing.T) {
	ws := t.TempDir()
	base := t.TempDir()
	reg, err := NewRegistry(ws, base)
	if err != nil {
		t.Fatal(err)
	}
	storeDir := filepath.Join(ws, "book-a", "output", "novel")
	st := storepkg.NewStore(storeDir)
	if err := st.Init(); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.Init(2); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.UpdatePhase(domain.PhaseWriting); err != nil {
		t.Fatal(err)
	}
	if err := st.Summaries.SaveSummary(domain.ChapterSummary{Chapter: 1, Title: "第一章", Summary: "开端"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.MarkChapterComplete(1, 1200, "", ""); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	reg.registerFeatureRoutes(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/projects/book-a/chapters", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("chapters status=%d body=%s", rec.Code, rec.Body.String())
	}
	var chapters struct {
		OK   bool `json:"ok"`
		Data struct {
			Chapters []chapterDTO `json:"chapters"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &chapters); err != nil {
		t.Fatal(err)
	}
	if !chapters.OK || len(chapters.Data.Chapters) != 1 || chapters.Data.Chapters[0].Title != "第一章" {
		t.Fatalf("unexpected chapters payload: %+v", chapters)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/projects/book-a/diag", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("diag status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestComplianceRouteCheckAndRecheck(t *testing.T) {
	ws := t.TempDir()
	reg, err := NewRegistry(ws, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	storeDir := filepath.Join(ws, "book-c", "output", "novel")
	st := storepkg.NewStore(storeDir)
	if err := st.Init(); err != nil {
		t.Fatal(err)
	}
	if err := st.Book.Save(domain.BookMetadata{
		Title: "合规测试", Synopsis: "这是一个长度足够用于合规测试的简介，描述清楚主角的目标、冲突和故事主线，避免简介过短警告。",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.Init(1); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.UpdatePhase(domain.PhaseWriting); err != nil {
		t.Fatal(err)
	}
	if err := st.Drafts.SaveFinalChapter(1, "第一章\n\n他站在桥边，最后选择自杀结束这一切。"); err != nil {
		t.Fatal(err)
	}
	if err := st.Progress.MarkChapterComplete(1, 100, "", ""); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	reg.registerFeatureRoutes(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/projects/book-c/compliance", strings.NewReader(`{"action":"recheck","platform":"测试平台","reason":"存在自残敏感内容"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("compliance status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK   bool `json:"ok"`
		Data struct {
			Markdown string `json:"markdown"`
			Report   struct {
				Verdict    string `json:"verdict"`
				Comparison *struct {
					New       []any `json:"new"`
					Remaining int   `json:"remaining"`
				} `json:"comparison"`
			} `json:"report"`
			Failures []struct {
				Platform string `json:"platform"`
				Note     string `json:"note"`
			} `json:"failures"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	// 平台不给驳回原因：不填 reason 也必须能复检并记录失败。
	if !out.OK || out.Data.Report.Verdict != "block" || len(out.Data.Failures) != 1 || out.Data.Failures[0].Platform != "测试平台" {
		t.Fatalf("unexpected compliance payload: %+v body=%s", out, rec.Body.String())
	}
	if out.Data.Report.Comparison == nil || out.Data.Report.Comparison.Remaining == 0 {
		t.Fatalf("recheck should include comparison, got %+v", out.Data.Report.Comparison)
	}
	if !strings.Contains(out.Data.Markdown, "自杀") {
		t.Fatalf("markdown should mention risky term, got %q", out.Data.Markdown)
	}
}

func TestGuardAllowsQueryTokenOnlyForEventStreams(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/events", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /api/projects/x", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	h := guard(mux, "tok")

	req := httptest.NewRequest(http.MethodGet, "/api/events?token=tok", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("SSE query token should be accepted, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/projects/x?token=tok", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("ordinary API must not accept query token, got %d", rec.Code)
	}
}
