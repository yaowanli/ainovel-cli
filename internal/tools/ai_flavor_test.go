package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/voocel/ainovel-cli/internal/domain"
	"github.com/voocel/ainovel-cli/internal/errs"
	"github.com/voocel/ainovel-cli/internal/store"
)

// setupPolishChapter 构造一个"已完成 + 已入打磨队列"的第 2 章。
func setupPolishChapter(t *testing.T, original string) *store.Store {
	t.Helper()
	s := store.NewStore(t.TempDir())
	if err := s.Init(); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := s.Progress.Init(10); err != nil {
		t.Fatalf("InitProgress: %v", err)
	}
	if err := s.Drafts.SaveDraft(2, original); err != nil {
		t.Fatalf("SaveDraft: %v", err)
	}
	if err := s.Drafts.SaveFinalChapter(2, original); err != nil {
		t.Fatalf("SaveFinalChapter: %v", err)
	}
	if err := s.Progress.MarkChapterComplete(2, domain.WordCount(original), "mystery", "quest"); err != nil {
		t.Fatalf("MarkChapterComplete: %v", err)
	}
	if err := s.Summaries.SaveSummary(domain.ChapterSummary{Chapter: 2, Title: "第二章", Summary: "原摘要"}); err != nil {
		t.Fatalf("SaveSummary: %v", err)
	}
	if err := s.Progress.SetPendingRewrites([]int{2}, "测试打磨"); err != nil {
		t.Fatalf("SetPendingRewrites: %v", err)
	}
	if err := s.Progress.SetFlow(domain.FlowPolishing); err != nil {
		t.Fatalf("SetFlow: %v", err)
	}
	return s
}

func polishArgs(t *testing.T, summary string) json.RawMessage {
	t.Helper()
	args, err := json.Marshal(map[string]any{
		"chapter":    2,
		"title":      "第二章",
		"summary":    summary,
		"characters": []string{"主角"},
		"key_events": []string{"无改动"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return args
}

// longBody 返回一段远超护栏最小规模的正文（约 330 字）。
func longBody() string {
	return strings.Repeat("夜色很沉，风声从瓦缝里钻进来，灯芯轻轻晃了一下。", 15)
}

// TestCommitChapterPolishLengthGuard 打磨只改文风：删掉三分之一就不再是打磨，
// 必须在写盘前拒绝。
func TestCommitChapterPolishLengthGuard(t *testing.T) {
	original := longBody()
	s := setupPolishChapter(t, original)

	// 大删：只留前 60%，超出 ±10%。
	polished := string([]rune(original)[:len([]rune(original))*6/10])
	if err := s.Drafts.SaveDraft(2, polished); err != nil {
		t.Fatal(err)
	}
	tool := newTestCommitChapterTool(s)
	_, err := tool.Execute(context.Background(), polishArgs(t, "缩写"))
	if err == nil {
		t.Fatal("缩短超过 10% 应被拒绝")
	}
	if !errors.Is(err, errs.ErrToolPrecondition) {
		t.Fatalf("应包装 ErrToolPrecondition，得到: %v", err)
	}
	// 拒绝必须发生在写盘前：终稿保持原文。
	onDisk, err := s.Drafts.LoadChapterText(2)
	if err != nil {
		t.Fatal(err)
	}
	if onDisk != original {
		t.Fatalf("拒绝后终稿不应被覆盖")
	}
}

// TestCommitChapterPolishSameLengthPassesAndReportsAIFlavor 同长度改写应通过，
// 且提交结果携带本章 AI 味报告（供 writer 自检与 TUI 展示）。
func TestCommitChapterPolishSameLengthPassesAndReportsAIFlavor(t *testing.T) {
	original := longBody()
	s := setupPolishChapter(t, original)
	polished := strings.Replace(original, "灯芯轻轻晃了一下", "灯芯抖了抖", 1)
	if polished == original {
		t.Fatal("测试正文未发生替换")
	}
	if err := s.Drafts.SaveDraft(2, polished); err != nil {
		t.Fatal(err)
	}
	tool := newTestCommitChapterTool(s)
	out, err := tool.Execute(context.Background(), polishArgs(t, "同长度改写"))
	if err != nil {
		t.Fatalf("同长度改写应通过: %v", err)
	}
	var payload struct {
		Rewritten bool `json:"rewritten"`
		AIFlavor  *struct {
			Chapter int    `json:"chapter"`
			Hash    string `json:"hash"`
		} `json:"ai_flavor"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		t.Fatalf("解析提交输出: %v", err)
	}
	if !payload.Rewritten || payload.AIFlavor == nil {
		t.Fatalf("提交输出应带 ai_flavor: %s", out)
	}
	if payload.AIFlavor.Chapter != 2 || payload.AIFlavor.Hash == "" {
		t.Fatalf("ai_flavor 指向错误章节或缺少哈希: %+v", payload.AIFlavor)
	}
	// 报告必须落盘，novel_context 才能读到。
	stored, err := s.AIFlavor.LoadChapter(2)
	if err != nil || stored == nil {
		t.Fatalf("报告未落盘: %v %v", stored, err)
	}
}
