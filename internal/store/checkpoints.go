package store

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sync/atomic"
	"time"

	"github.com/voocel/ainovel-cli/internal/domain"
)

const checkpointsFile = "meta/checkpoints.jsonl"

// CheckpointStore 管理 step 级 checkpoint 的追加与查询。
// 磁盘格式：meta/checkpoints.jsonl，只追加；查询走内存镜像。
// 不变量：cache 与 byScope/byStep/byDigest 索引都是 checkpoints.jsonl 的镜像，
// 由 loadFromDisk / Append / Reset 单点维护。
// 并发：cache 与索引受 io.mu 保护，写走 Lock、读走 RLock。
//
// 为什么需要索引：cache 只追加，"最新一条"总在尾部，但按 (scope, step, digest)
// 查重要反向扫描。checkpoint 数与章节数、工具调用次数同阶增长，500 章规模下
// Append 的幂等去重和 LatestByStep 都是 O(n)，而 advance_gate 每次派发前都要调
// LatestByStep。改用 map 后这些查询是 O(1)。
type CheckpointStore struct {
	io      *IO
	seqGen  atomic.Int64
	cache   []domain.Checkpoint
	loadErr error

	byScope  map[domain.ScopeKey]int // 各 scope 最新一条在 cache 中的下标
	byStep   map[stepKey]int         // 各 (scope, step) 最新一条的下标
	byDigest map[digestKey]int       // (scope, step, digest) 的首次出现下标，用于幂等去重
}

// stepKey 定位 (scope, step)。
type stepKey struct {
	scope domain.ScopeKey
	step  string
}

// digestKey 定位 (scope, step, digest)，用于幂等重放判定。
type digestKey struct {
	scope  domain.ScopeKey
	step   string
	digest string
}

// NewCheckpointStore 创建 checkpoint 存储，从磁盘一次性加载已有 checkpoint 到 cache。
func NewCheckpointStore(io *IO) *CheckpointStore {
	cs := &CheckpointStore{io: io}
	cs.loadFromDisk()
	return cs
}

// reindex 从 cache 全量重建索引。loadFromDisk 与 Reset 走这里，
// 保证"cache 与索引同源"这条不变量只有一个实现。
func (cs *CheckpointStore) reindex() {
	cs.byScope = make(map[domain.ScopeKey]int, len(cs.cache))
	cs.byStep = make(map[stepKey]int, len(cs.cache))
	cs.byDigest = make(map[digestKey]int, len(cs.cache))
	for i, cp := range cs.cache {
		key := cp.Scope.Key()
		cs.byScope[key] = i
		cs.byStep[stepKey{scope: key, step: cp.Step}] = i
		if cp.Digest != "" {
			dk := digestKey{scope: key, step: cp.Step, digest: cp.Digest}
			// 首次出现即幂等命中点：重放同一份内容应返回最早那条。
			if _, exists := cs.byDigest[dk]; !exists {
				cs.byDigest[dk] = i
			}
		}
	}
}

// loadFromDisk 一次性把磁盘 jsonl 读进 cache 并恢复 seqGen。
func (cs *CheckpointStore) loadFromDisk() {
	cs.io.mu.Lock()
	defer cs.io.mu.Unlock()

	cs.cache, cs.loadErr = readCheckpointsFile(cs.io.path(checkpointsFile))
	var maxSeq int64
	for _, cp := range cs.cache {
		if cp.Seq > maxSeq {
			maxSeq = cp.Seq
		}
	}
	cs.seqGen.Store(maxSeq)
	cs.reindex()
}

// Append 追加一条 checkpoint。
// 幂等：相同 Scope + Step + Digest 已存在则跳过写入，直接返回已有记录。
func (cs *CheckpointStore) Append(scope domain.Scope, step, artifact, digest string) (*domain.Checkpoint, error) {
	cs.io.mu.Lock()
	defer cs.io.mu.Unlock()
	if cs.loadErr != nil {
		return nil, fmt.Errorf("checkpoint store 初始化失败: %w", cs.loadErr)
	}

	scopeKey := scope.Key()
	if digest != "" {
		if i, ok := cs.byDigest[digestKey{scope: scopeKey, step: step, digest: digest}]; ok {
			cp := cs.cache[i]
			return &cp, nil
		}
	}

	// seq 写成功后才推进，避免写失败留下永久跳号。
	// 已持 io.mu 写锁，Load+Store 之间不会被并发抢占。
	seq := cs.seqGen.Load() + 1
	cp := domain.Checkpoint{
		Seq:        seq,
		Scope:      scope,
		Step:       step,
		Artifact:   artifact,
		Digest:     digest,
		OccurredAt: time.Now(),
	}

	data, err := json.Marshal(cp)
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	if err := cs.io.AppendLineUnlocked(checkpointsFile, data); err != nil {
		return nil, err
	}
	cs.seqGen.Store(seq)
	cs.indexAppend(cp)
	return &cp, nil
}

// indexAppend 把刚追加的 checkpoint 记入索引。调用方必须持有写锁且刚写过 cache。
func (cs *CheckpointStore) indexAppend(cp domain.Checkpoint) {
	i := len(cs.cache)
	cs.cache = append(cs.cache, cp)
	key := cp.Scope.Key()
	cs.byScope[key] = i
	cs.byStep[stepKey{scope: key, step: cp.Step}] = i
	if cp.Digest != "" {
		dk := digestKey{scope: key, step: cp.Step, digest: cp.Digest}
		if _, exists := cs.byDigest[dk]; !exists {
			cs.byDigest[dk] = i
		}
	}
}

// AppendArtifact 计算 artifact 内容指纹后追加 checkpoint。
func (cs *CheckpointStore) AppendArtifact(scope domain.Scope, step, artifact string) (*domain.Checkpoint, error) {
	if artifact == "" {
		return cs.Append(scope, step, "", "")
	}
	data, err := cs.io.ReadFile(artifact)
	if err != nil {
		return nil, fmt.Errorf("digest artifact %s: %w", artifact, err)
	}
	sum := sha256.Sum256(data)
	return cs.Append(scope, step, artifact, "sha256:"+hex.EncodeToString(sum[:]))
}

// AppendArtifacts 为同一步骤的多个正式工件生成组合指纹。
// Artifact 保留第一个主工件路径；任一关联工件变化都会产生新 checkpoint。
func (cs *CheckpointStore) AppendArtifacts(scope domain.Scope, step string, artifacts ...string) (*domain.Checkpoint, error) {
	if len(artifacts) == 0 {
		return cs.Append(scope, step, "", "")
	}
	h := sha256.New()
	for _, artifact := range artifacts {
		data, err := cs.io.ReadFile(artifact)
		if err != nil {
			return nil, fmt.Errorf("digest artifact %s: %w", artifact, err)
		}
		_, _ = h.Write([]byte(artifact))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(data)
		_, _ = h.Write([]byte{0})
	}
	return cs.Append(scope, step, artifacts[0], "sha256:"+hex.EncodeToString(h.Sum(nil)))
}

// Latest 返回指定 scope 的最新 checkpoint。
func (cs *CheckpointStore) Latest(scope domain.Scope) *domain.Checkpoint {
	cs.io.mu.RLock()
	defer cs.io.mu.RUnlock()
	i, ok := cs.byScope[scope.Key()]
	if !ok {
		return nil
	}
	cp := cs.cache[i]
	return &cp
}

// LatestByStep 返回指定 scope + step 的最新 checkpoint。
func (cs *CheckpointStore) LatestByStep(scope domain.Scope, step string) *domain.Checkpoint {
	cs.io.mu.RLock()
	defer cs.io.mu.RUnlock()
	i, ok := cs.byStep[stepKey{scope: scope.Key(), step: step}]
	if !ok {
		return nil
	}
	cp := cs.cache[i]
	return &cp
}

// LatestGlobal 返回全局最新 checkpoint（不区分 scope）。
func (cs *CheckpointStore) LatestGlobal() *domain.Checkpoint {
	cs.io.mu.RLock()
	defer cs.io.mu.RUnlock()
	if len(cs.cache) == 0 {
		return nil
	}
	cp := cs.cache[len(cs.cache)-1]
	return &cp
}

// All 返回全部 checkpoint 列表副本（按 seq 递增）。
func (cs *CheckpointStore) All() []domain.Checkpoint {
	cs.io.mu.RLock()
	defer cs.io.mu.RUnlock()
	if len(cs.cache) == 0 {
		return nil
	}
	out := make([]domain.Checkpoint, len(cs.cache))
	copy(out, cs.cache)
	return out
}

// Reset 清空 checkpoint 文件与 cache。仅在新建小说时使用。
// 先删文件再清内存：删除失败时保留 cache 与 seqGen，避免内存与磁盘状态错位。
func (cs *CheckpointStore) Reset() error {
	cs.io.mu.Lock()
	defer cs.io.mu.Unlock()
	if err := cs.io.RemoveFileUnlocked(checkpointsFile); err != nil {
		return err
	}
	cs.seqGen.Store(0)
	cs.cache = nil
	cs.loadErr = nil
	cs.reindex()
	return nil
}

// InitError 返回构造时加载 checkpoint 镜像的错误。Store.Init 必须先检查它，
// 防止损坏的 jsonl 被解释成“没有 checkpoint”。
func (cs *CheckpointStore) InitError() error {
	cs.io.mu.RLock()
	defer cs.io.mu.RUnlock()
	return cs.loadErr
}

// readCheckpointsFile 严格解析 jsonl；尾部截断也是需要用户可见的持久化错误。
func readCheckpointsFile(path string) ([]domain.Checkpoint, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = f.Close() }()

	var result []domain.Checkpoint
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		raw := scanner.Bytes()
		if len(raw) == 0 {
			continue
		}
		var cp domain.Checkpoint
		if err := json.Unmarshal(raw, &cp); err != nil {
			return nil, fmt.Errorf("parse %s line %d: %w", checkpointsFile, lineNo, err)
		}
		result = append(result, cp)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scan %s: %w", checkpointsFile, err)
	}
	return result, nil
}
