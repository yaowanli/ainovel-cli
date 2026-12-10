package store

import (
	"errors"
	"testing"

	"github.com/voocel/ainovel-cli/internal/aiflavor"
	"github.com/voocel/ainovel-cli/internal/domain"
	"github.com/voocel/ainovel-cli/internal/errs"
)

// TestEnqueuePolish_AppendsAndSetsFlow 锁定 /deai 入队语义：保留既有返工队列，
// 只追加新章，并把 Flow 置为 polishing。
func TestEnqueuePolish_AppendsAndSetsFlow(t *testing.T) {
	store := NewStore(t.TempDir())
	if err := store.Progress.Save(&domain.Progress{
		Phase:             domain.PhaseWriting,
		Flow:              domain.FlowRewriting,
		CompletedChapters: []int{1, 2, 3, 4},
		PendingRewrites:   []int{3},
		RewriteReason:     "editor 判定",
	}); err != nil {
		t.Fatal(err)
	}
	// rewriting → polishing 不是合法迁移，必须先回到 writing 才能打磨。
	if _, err := store.Progress.EnqueuePolish([]int{2}, "去AI味"); err == nil {
		t.Fatal("返工进行中不应允许直接进入打磨")
	}

	if err := store.Progress.SetFlow(domain.FlowWriting); err != nil {
		t.Fatal(err)
	}
	p, err := store.Progress.EnqueuePolish([]int{2, 4, 2}, "去AI味")
	if err != nil {
		t.Fatalf("EnqueuePolish: %v", err)
	}
	if p.Flow != domain.FlowPolishing {
		t.Fatalf("Flow = %s, want polishing", p.Flow)
	}
	want := []int{3, 2, 4}
	if len(p.PendingRewrites) != len(want) {
		t.Fatalf("队列 = %v, want %v", p.PendingRewrites, want)
	}
	for i := range want {
		if p.PendingRewrites[i] != want[i] {
			t.Fatalf("队列 = %v, want %v", p.PendingRewrites, want)
		}
	}
	if p.RewriteReason != "去AI味" {
		t.Fatalf("reason = %q", p.RewriteReason)
	}

	// 再次入队同一批章：幂等，不重复追加。
	p2, err := store.Progress.EnqueuePolish([]int{2}, "去AI味")
	if err != nil {
		t.Fatalf("重复入队应幂等: %v", err)
	}
	if len(p2.PendingRewrites) != len(want) {
		t.Fatalf("重复入队后队列 = %v", p2.PendingRewrites)
	}
}

// TestEnqueuePolish_RejectsUnfinishedChapters 未完成章没有终稿，不能进入打磨队列。
func TestEnqueuePolish_RejectsUnfinishedChapters(t *testing.T) {
	store := NewStore(t.TempDir())
	if err := store.Progress.Save(&domain.Progress{
		Phase:             domain.PhaseWriting,
		CompletedChapters: []int{1},
	}); err != nil {
		t.Fatal(err)
	}
	_, err := store.Progress.EnqueuePolish([]int{1, 2}, "去AI味")
	if err == nil {
		t.Fatal("未完成章应被拒绝")
	}
	if !errors.Is(err, errs.ErrToolPrecondition) {
		t.Fatalf("应包装 ErrToolPrecondition，得到: %v", err)
	}
}

// TestAIFlavorStore_AppendDedupesAndKeepsLatest 验证追加日志按 chapter+hash 去重，
// 同章改文后保留最新一份。
func TestAIFlavorStore_AppendDedupesAndKeepsLatest(t *testing.T) {
	store := NewStore(t.TempDir())
	first := aiflavor.Analyze(aiflavor.Input{Chapter: 1, Text: "第一版正文。"})
	second := aiflavor.Analyze(aiflavor.Input{Chapter: 1, Text: "第二版正文，改过了。"})
	third := aiflavor.Analyze(aiflavor.Input{Chapter: 2, Text: "第二章。"})

	added, err := store.AIFlavor.Append(first, second, third)
	if err != nil {
		t.Fatalf("Append: %v", err)
	}
	if len(added) != 3 {
		t.Fatalf("首轮应新增 3 条，得 %d", len(added))
	}
	again, err := store.AIFlavor.Append(first)
	if err != nil {
		t.Fatalf("重复 Append: %v", err)
	}
	if len(again) != 0 {
		t.Fatalf("同一正文重复扫描不应新增，得 %d", len(again))
	}

	all, err := store.AIFlavor.LoadAll()
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("应有 2 章各一条，得 %d", len(all))
	}
	latest, err := store.AIFlavor.LoadChapter(1)
	if err != nil || latest == nil {
		t.Fatalf("LoadChapter: %v %v", latest, err)
	}
	if latest.Hash != second.Hash {
		t.Fatalf("第 1 章应保留最新报告")
	}
	recent, err := store.AIFlavor.Recent(1)
	if err != nil {
		t.Fatal(err)
	}
	if len(recent) != 1 || recent[0].Chapter != 2 {
		t.Fatalf("Recent(1) = %+v", recent)
	}

	// 新实例重新加载：追加日志可重放。
	reloaded := NewStore(store.Dir())
	after, err := reloaded.AIFlavor.LoadAll()
	if err != nil {
		t.Fatalf("重新加载: %v", err)
	}
	if len(after) != 2 {
		t.Fatalf("重新加载应得 2 条，得 %d", len(after))
	}
}
