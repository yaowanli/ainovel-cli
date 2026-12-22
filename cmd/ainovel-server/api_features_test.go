package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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
