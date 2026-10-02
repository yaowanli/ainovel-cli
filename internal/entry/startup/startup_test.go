package startup

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/voocel/ainovel-cli/internal/host"
)

func TestLoadPromptFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "prompt.txt")
	if err := os.WriteFile(path, []byte("  一个修仙故事\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := LoadPromptFile(path)
	if err != nil {
		t.Fatalf("LoadPromptFile: %v", err)
	}
	if got != "一个修仙故事" {
		t.Errorf("应去首尾空白，实际 %q", got)
	}
}

func TestLoadPromptFileMissing(t *testing.T) {
	if _, err := LoadPromptFile(filepath.Join(t.TempDir(), "nope.txt")); err == nil {
		t.Error("文件不存在应报错")
	}
}

func TestPrepareQuick(t *testing.T) {
	got, err := PrepareQuick("  写个悬疑  ")
	if err != nil {
		t.Fatal(err)
	}
	if got != "写个悬疑" {
		t.Errorf("应去首尾空白，实际 %q", got)
	}
	if _, err := PrepareQuick("   "); err == nil {
		t.Error("空 prompt 应报错")
	}
}

// ApplyReply 必须存 Raw（含 [DRAFT]）而非 Message，否则模型下一轮看不到自己写的草稿。
func TestCoCreateSessionStoresRawForAccumulation(t *testing.T) {
	s := NewCoCreateSession("初始需求")
	s.ApplyReply(host.CoCreateReply{
		Message: "精简版",
		Raw:     "完整推理 + [DRAFT]草稿",
		Prompt:  "创作指令",
		Ready:   true,
	})
	hist := s.History()
	if len(hist) != 2 {
		t.Fatalf("history 长度 = %d, want 2", len(hist))
	}
	if hist[1].Content != "完整推理 + [DRAFT]草稿" {
		t.Errorf("assistant 轮应存 Raw，实际 %q", hist[1].Content)
	}
	if s.DraftPrompt() != "创作指令" {
		t.Errorf("DraftPrompt = %q", s.DraftPrompt())
	}
	if !s.Ready() || !s.CanStart() {
		t.Error("Ready 后应可启动")
	}
}

// Prompt 为空时必须保留上一轮 draft，否则用户已积累的创作指令会被降级路径清空。
func TestCoCreateSessionKeepsDraftWhenPromptEmpty(t *testing.T) {
	s := NewCoCreateSession("初始需求")
	s.ApplyReply(host.CoCreateReply{Message: "a", Prompt: "第一版指令"})
	s.ApplyReply(host.CoCreateReply{Message: "b", Prompt: ""})
	if s.DraftPrompt() != "第一版指令" {
		t.Errorf("空 Prompt 不应覆盖已有 draft，实际 %q", s.DraftPrompt())
	}
}

// suggestions 每轮覆盖；用户一开口就作废旧建议。
func TestCoCreateSessionSuggestionsLifecycle(t *testing.T) {
	s := NewCoCreateSession("初始需求")
	s.ApplyReply(host.CoCreateReply{Message: "a", Suggestions: []string{"选1", "选2"}})
	if len(s.Suggestions()) != 2 {
		t.Fatalf("suggestions = %v", s.Suggestions())
	}
	s.AppendUser("我自己来说")
	if len(s.Suggestions()) != 0 {
		t.Errorf("用户发言后旧建议应作废，实际 %v", s.Suggestions())
	}
	s.ApplyReply(host.CoCreateReply{Message: "b", Suggestions: []string{"新1"}})
	if len(s.Suggestions()) != 1 || s.Suggestions()[0] != "新1" {
		t.Errorf("新一轮建议应覆盖，实际 %v", s.Suggestions())
	}
}

func TestCoCreateSessionAppendUserIgnoresBlank(t *testing.T) {
	s := NewCoCreateSession("初始需求")
	before := len(s.History())
	s.AppendUser("   \n\t ")
	if len(s.History()) != before {
		t.Error("空白输入不应进入 history")
	}
}

func TestCoCreateSessionDeltaRouting(t *testing.T) {
	s := NewCoCreateSession("初始需求")
	s.ApplyDelta(host.CoCreateProgressThinking, " 正在想 ")
	s.ApplyDelta(host.CoCreateProgressReply, " 正在答 ")
	if s.StreamThinking() != "正在想" {
		t.Errorf("StreamThinking = %q", s.StreamThinking())
	}
	if s.StreamReply() != "正在答" {
		t.Errorf("StreamReply = %q", s.StreamReply())
	}
	// ApplyReply 开始新一轮时清空两路流式缓冲。
	s.ApplyReply(host.CoCreateReply{Message: "a", Prompt: "p"})
	if s.StreamThinking() != "" || s.StreamReply() != "" {
		t.Error("新一轮开始应清空流式缓冲")
	}
}

// History 必须返回副本，否则 UI 侧改动会污染模型上下文。
func TestCoCreateSessionHistoryIsCopy(t *testing.T) {
	s := NewCoCreateSession("初始需求")
	h := s.History()
	h[0].Content = "被篡改"
	if s.History()[0].Content != "初始需求" {
		t.Error("History 应返回副本")
	}
}

// nil 接收者必须安全：TUI 在会话尚未创建时就会读这些字段。
func TestCoCreateSessionNilSafe(t *testing.T) {
	var s *CoCreateSession
	s.ApplyReply(host.CoCreateReply{Message: "x"})
	s.AppendUser("x")
	s.ApplyDelta("thinking", "x")
	if s.History() != nil || s.StreamReply() != "" || s.Suggestions() != nil ||
		s.DraftPrompt() != "" || s.Ready() || s.InitialInput() != "" || s.CanStart() {
		t.Error("nil 会话的所有读取应返回零值")
	}
	if _, err := s.BuildPrompt(); err == nil {
		t.Error("nil 会话 BuildPrompt 应报错")
	}
}

func TestCoCreateSessionBuildPrompt(t *testing.T) {
	s := NewCoCreateSession("初始需求")
	if _, err := s.BuildPrompt(); err == nil {
		t.Error("无 draft 时应报错")
	}
	s.ApplyReply(host.CoCreateReply{Message: "a", Prompt: "指令"})
	got, err := s.BuildPrompt()
	if err != nil {
		t.Fatal(err)
	}
	if got != "指令" {
		t.Errorf("BuildPrompt = %q", got)
	}
}
