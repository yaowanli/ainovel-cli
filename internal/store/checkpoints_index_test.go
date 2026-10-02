package store

import (
	"testing"

	"github.com/voocel/ainovel-cli/internal/domain"
)

// 索引取代线性扫描后，必须与原语义完全一致：Latest / LatestByStep 取"最新"，
// Append 的幂等去重取"最早同指纹"。
func TestCheckpointStoreIndexMatchesLinearSemantics(t *testing.T) {
	dir := t.TempDir()
	st := NewStore(dir)
	if err := st.Init(); err != nil {
		t.Fatal(err)
	}

	scopes := []domain.Scope{
		domain.ChapterScope(1),
		domain.ChapterScope(2),
		domain.ArcScope(1, 1),
		domain.VolumeScope(1),
		domain.GlobalScope(),
	}
	steps := []string{"plan", "draft", "commit"}

	// 交错写入，覆盖同 scope 多 step、同 step 多 digest、以及重复 digest。
	for round, scope := range scopes {
		for _, step := range steps {
			digest := "sha256:round" + string(rune('A'+round))
			if _, err := st.Checkpoints.Append(scope, step, "a/"+step, digest); err != nil {
				t.Fatalf("append %v/%s: %v", scope, step, err)
			}
			// 同 (scope, step, digest) 重放：必须幂等，不产生新记录。
			cp, err := st.Checkpoints.Append(scope, step, "a/"+step, digest)
			if err != nil {
				t.Fatal(err)
			}
			if cp.Artifact != "a/"+step {
				t.Errorf("幂等重放应返回已有记录，实际 %+v", cp)
			}
		}
	}

	for _, scope := range scopes {
		latest := st.Checkpoints.Latest(scope)
		if latest == nil {
			t.Fatalf("scope %v 无 checkpoint", scope)
		}
		if !latest.Scope.Matches(scope) {
			t.Errorf("Latest(%v) 返回了别的 scope：%v", scope, latest.Scope)
		}
		if latest.Step != steps[len(steps)-1] {
			t.Errorf("Latest(%v) 应为最后写入的 step %q，实际 %q", scope, steps[len(steps)-1], latest.Step)
		}
		for _, step := range steps {
			got := st.Checkpoints.LatestByStep(scope, step)
			if got == nil {
				t.Fatalf("LatestByStep(%v, %s) 为空", scope, step)
			}
			if got.Step != step || !got.Scope.Matches(scope) {
				t.Errorf("LatestByStep(%v, %s) 返回 %+v", scope, step, got)
			}
		}
	}

	// 不存在的组合必须返回 nil，不能因索引缺省值而误命中。
	if got := st.Checkpoints.Latest(domain.ChapterScope(99)); got != nil {
		t.Errorf("未写入的 scope 不应有记录：%+v", got)
	}
	if got := st.Checkpoints.LatestByStep(domain.ChapterScope(1), "nonexistent"); got != nil {
		t.Errorf("未写入的 step 不应有记录：%+v", got)
	}

	// 全局 scope 与无关字段的构造互为 Matches，索引必须同样命中。
	if got := st.Checkpoints.Latest(domain.Scope{Kind: domain.ScopeGlobal, Chapter: 7}); got == nil {
		t.Error("带无关字段的 global scope 应命中同一条记录")
	}
}

// Reset 后索引必须一并清空，否则会指向已删除的 cache 下标。
func TestCheckpointStoreResetClearsIndex(t *testing.T) {
	dir := t.TempDir()
	st := NewStore(dir)
	if err := st.Init(); err != nil {
		t.Fatal(err)
	}
	scope := domain.ChapterScope(1)
	if _, err := st.Checkpoints.Append(scope, "plan", "a", "sha256:x"); err != nil {
		t.Fatal(err)
	}
	if st.Checkpoints.Latest(scope) == nil {
		t.Fatal("写入后应可查到")
	}
	if err := st.Checkpoints.Reset(); err != nil {
		t.Fatal(err)
	}
	if got := st.Checkpoints.Latest(scope); got != nil {
		t.Errorf("Reset 后不应残留记录：%+v", got)
	}
	if got := st.Checkpoints.LatestByStep(scope, "plan"); got != nil {
		t.Errorf("Reset 后 step 索引不应残留：%+v", got)
	}
	// 重置后同指纹应能重新写入（幂等表已清空）。
	cp, err := st.Checkpoints.Append(scope, "plan", "a", "sha256:x")
	if err != nil {
		t.Fatal(err)
	}
	if cp.Seq != 1 {
		t.Errorf("Reset 后 seq 应从 1 重新开始，实际 %d", cp.Seq)
	}
}

// 重启后索引必须从磁盘重建，不能只存在于内存。
func TestCheckpointStoreRebuildsIndexOnReload(t *testing.T) {
	dir := t.TempDir()
	st := NewStore(dir)
	if err := st.Init(); err != nil {
		t.Fatal(err)
	}
	scope := domain.ChapterScope(4)
	if _, err := st.Checkpoints.Append(scope, "draft", "d", "sha256:a"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Checkpoints.Append(scope, "commit", "c", "sha256:b"); err != nil {
		t.Fatal(err)
	}

	reopened := NewStore(dir)
	if got := reopened.Checkpoints.Latest(scope); got == nil || got.Step != "commit" {
		t.Errorf("重开后 Latest 应为 commit，实际 %+v", got)
	}
	if got := reopened.Checkpoints.LatestByStep(scope, "draft"); got == nil {
		t.Error("重开后 step 索引丢失")
	}
	// 幂等表也必须跨重启生效。
	cp, err := reopened.Checkpoints.Append(scope, "draft", "d", "sha256:a")
	if err != nil {
		t.Fatal(err)
	}
	if cp.Seq != 1 {
		t.Errorf("重开后重放同指纹应返回原记录（seq=1），实际 %d", cp.Seq)
	}
}
