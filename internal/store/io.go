package store

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
)

// IO 封装文件系统读写操作，提供加锁和原子写入。
// 每个子存储持有独立的 IO 实例，拥有各自的 sync.RWMutex。
type IO struct {
	dir string
	mu  sync.RWMutex
}

func newIO(dir string) *IO {
	return &IO{dir: dir}
}

func (io *IO) path(rel string) string {
	return filepath.Join(io.dir, rel)
}

func (io *IO) ReadFile(rel string) ([]byte, error) {
	io.mu.RLock()
	defer io.mu.RUnlock()
	return io.ReadFileUnlocked(rel)
}

func (io *IO) ReadFileUnlocked(rel string) ([]byte, error) {
	return os.ReadFile(io.path(rel))
}

func (io *IO) WriteFileUnlocked(rel string, data []byte) error {
	p := io.path(rel)
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(p)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() {
		if err := os.Remove(tmpPath); err != nil && !os.IsNotExist(err) {
			slog.Debug("清理临时文件失败", "module", "store.io", "path", tmpPath, "err", err)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, p); err != nil {
		return err
	}
	// 落盘的是目录项，不 sync 目录的话断电可能出现"数据已写但目录项丢失"，
	// 表现为新文件消失且旧文件也不在。tmp.Sync 只保证文件数据，不保证 rename 可见。
	// 失败不向上传播：rename 已成功，文件内容就在那里，报错反而会让调用方重试。
	if err := syncDir(dir); err != nil {
		slog.Debug("sync 目录失败，rename 可能未在崩溃后持久", "module", "store.io", "dir", dir, "err", err)
	}
	return nil
}

// syncDir fsync 目录项，使 rename 结果对崩溃恢复可见。
// 部分平台/文件系统不支持对目录 Sync（如 Windows 卷），调用方按 best-effort 处理。
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	if err := d.Sync(); err != nil {
		_ = d.Close()
		return err
	}
	return d.Close()
}

func (io *IO) ReadJSON(rel string, v any) error {
	io.mu.RLock()
	defer io.mu.RUnlock()
	return io.ReadJSONUnlocked(rel, v)
}

func (io *IO) ReadJSONUnlocked(rel string, v any) error {
	data, err := io.ReadFileUnlocked(rel)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func (io *IO) WriteJSON(rel string, v any) error {
	io.mu.Lock()
	defer io.mu.Unlock()
	return io.WriteJSONUnlocked(rel, v)
}

func (io *IO) WriteJSONUnlocked(rel string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return io.WriteFileUnlocked(rel, data)
}

func (io *IO) WriteMarkdown(rel string, content string) error {
	io.mu.Lock()
	defer io.mu.Unlock()
	return io.WriteFileUnlocked(rel, []byte(content))
}

// WriteMarkdownUnlocked 写出 .md sidecar。约定：每个 .md 都是对应 .json 的
// best-effort 人类可读视图，绝非数据源——运行时与导出一律从 .json 重新渲染。
// 各 Save 方法在同一写锁内先写 .json 再写此 .md，是两次独立的 tmp+rename；
// 二者之间崩溃会留下 .md 落后于 .json，这是可接受的（无人把 .md 当数据读，
// 下次写同一 scope 即自愈）。故意不为此加两文件原子提交——那是过度设计。
func (io *IO) WriteMarkdownUnlocked(rel string, content string) error {
	return io.WriteFileUnlocked(rel, []byte(content))
}

func (io *IO) AppendLine(rel string, data []byte) error {
	io.mu.Lock()
	defer io.mu.Unlock()
	return io.AppendLineUnlocked(rel, data)
}

func (io *IO) AppendLineUnlocked(rel string, data []byte) error {
	p := io.path(rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if _, err = f.Write(data); err != nil {
		return err
	}
	return f.Sync()
}

// syncFileUnlocked 在幂等重放时确认已存在的追加记录已持久化。
// 调用方负责持有 io.mu 写锁。
func (io *IO) syncFileUnlocked(rel string) error {
	f, err := os.OpenFile(io.path(rel), os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func (io *IO) RemoveFile(rel string) error {
	io.mu.Lock()
	defer io.mu.Unlock()
	return io.RemoveFileUnlocked(rel)
}

func (io *IO) RemoveFileUnlocked(rel string) error {
	err := os.Remove(io.path(rel))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func (io *IO) WithWriteLock(fn func() error) error {
	io.mu.Lock()
	defer io.mu.Unlock()
	return fn()
}

// EnsureDirs 创建指定的子目录。
func (io *IO) EnsureDirs(dirs []string) error {
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(io.dir, d), 0o755); err != nil {
			return fmt.Errorf("create dir %s: %w", d, err)
		}
	}
	return nil
}

// Stamp 是文件的廉价指纹，用于内存缓存失效判断（mtime + size）。
type Stamp struct {
	ModTimeUnixNano int64
	Size            int64
	Exists          bool
}

// StatUnlocked 取文件指纹，不读内容。文件不存在时返回 Exists=false 而非报错，
// 供调用方区分"未写过"与"读失败"。
func (io *IO) StatUnlocked(rel string) Stamp {
	info, err := os.Stat(io.path(rel))
	if err != nil {
		return Stamp{}
	}
	return Stamp{ModTimeUnixNano: info.ModTime().UnixNano(), Size: info.Size(), Exists: true}
}

// Stat 取文件指纹。
func (io *IO) Stat(rel string) Stamp {
	io.mu.RLock()
	defer io.mu.RUnlock()
	return io.StatUnlocked(rel)
}
