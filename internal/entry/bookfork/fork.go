// Package bookfork 提供“整本重写 / 新版本分支”工作流入口：
// 保留旧版目录与里程碑不动，在新目录初始化一个继承校验策略和导出配置的 vN 工作区。
package bookfork

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/voocel/ainovel-cli/internal/domain"
)

// Options 控制一次 fork。
type Options struct {
	SourceDir    string
	TargetDir    string
	Label        string // 缺省按源版本自动递增：v2、v3…
	CopyContract bool   // 默认 true：继承 hard_facts/endings/forbidden/allow_repeats 等校验策略
	OutlinePath  string // 可选：新版 prompt/outline 文件，复制为 <target>/prompt.md
	Stdout       io.Writer
}

// Result 是 fork 产物摘要。
type Result struct {
	SourceDir      string   `json:"source_dir"`
	TargetDir      string   `json:"target_dir"`
	Version        string   `json:"version"`
	Inherited      []string `json:"inherited"`
	SourcePhase    string   `json:"source_phase,omitempty"`
	SourceChapters int      `json:"source_chapters,omitempty"`
	SourceWords    int      `json:"source_words,omitempty"`
}

type versionRecord struct {
	Version        string   `json:"version"`
	SourceDir      string   `json:"source_dir"`
	SourcePhase    string   `json:"source_phase,omitempty"`
	SourceChapters int      `json:"source_chapters,omitempty"`
	SourceWords    int      `json:"source_words,omitempty"`
	Inherited      []string `json:"inherited"`
	CreatedAt      string   `json:"created_at"`
	Note           string   `json:"note,omitempty"`
}

// Run 创建新版本工作区。旧目录只读，不会被修改或覆盖。
func Run(opts Options) (*Result, error) {
	src := strings.TrimSpace(opts.SourceDir)
	dst := strings.TrimSpace(opts.TargetDir)
	if src == "" || dst == "" {
		return nil, fmt.Errorf("fork: 需要源书目录和目标目录")
	}
	srcAbs, err := filepath.Abs(src)
	if err != nil {
		return nil, fmt.Errorf("fork: 解析源目录失败：%w", err)
	}
	dstAbs, err := filepath.Abs(dst)
	if err != nil {
		return nil, fmt.Errorf("fork: 解析目标目录失败：%w", err)
	}
	if srcAbs == dstAbs {
		return nil, fmt.Errorf("fork: 目标目录不能与源目录相同（旧版必须保留）")
	}
	if _, err := os.Stat(filepath.Join(srcAbs, "meta", "book.json")); err != nil {
		return nil, fmt.Errorf("fork: 源目录缺少 meta/book.json：%w", err)
	}
	if entries, err := os.ReadDir(dstAbs); err == nil && len(entries) > 0 {
		return nil, fmt.Errorf("fork: 目标目录已存在且非空：%s", dstAbs)
	}

	version := strings.TrimSpace(opts.Label)
	if version == "" {
		version = nextVersion(srcAbs)
	}

	inherited := []string{}
	// 1. 作品元信息
	if err := copyFile(filepath.Join(srcAbs, "meta", "book.json"), filepath.Join(dstAbs, "meta", "book.json")); err != nil {
		return nil, err
	}
	inherited = append(inherited, "meta/book.json")
	// 2. 本书用户规则 / 作者修订文风
	for _, rel := range []string{"meta/user_rules.json", "meta/author_revision_style.json"} {
		if fileExists(filepath.Join(srcAbs, rel)) {
			if err := copyFile(filepath.Join(srcAbs, rel), filepath.Join(dstAbs, rel)); err != nil {
				return nil, err
			}
			inherited = append(inherited, rel)
		}
	}
	// 3. 校验策略（书级契约：hard_facts/endings/forbidden/allow_repeats/word_range 等）
	if opts.CopyContract && fileExists(filepath.Join(srcAbs, "meta", "contract.json")) {
		if err := copyFile(filepath.Join(srcAbs, "meta", "contract.json"), filepath.Join(dstAbs, "meta", "contract.json")); err != nil {
			return nil, err
		}
		inherited = append(inherited, "meta/contract.json")
	}

	// 4. 新 outline：整本重写的输入提示词写入新目录，旧版 prompt 不改动。
	if opts.OutlinePath != "" {
		data, err := os.ReadFile(opts.OutlinePath)
		if err != nil {
			return nil, fmt.Errorf("fork: 读取新 outline 失败：%w", err)
		}
		if err := os.WriteFile(filepath.Join(dstAbs, "prompt.md"), data, 0o644); err != nil {
			return nil, fmt.Errorf("fork: 写入 prompt.md 失败：%w", err)
		}
		inherited = append(inherited, "prompt.md")
	}

	// 源版里程碑快照：保留旧版位置与进度事实，便于回溯；新版不复制正文章节。
	var srcPhase string
	var srcChapters, srcWords int
	if data, err := os.ReadFile(filepath.Join(srcAbs, "meta", "progress.json")); err == nil {
		var p domain.Progress
		if json.Unmarshal(data, &p) == nil {
			srcPhase = string(p.Phase)
			srcChapters = len(p.CompletedChapters)
			srcWords = p.TotalWordCount
		}
	}
	record := versionRecord{
		Version:        version,
		SourceDir:      srcAbs,
		SourcePhase:    srcPhase,
		SourceChapters: srcChapters,
		SourceWords:    srcWords,
		Inherited:      inherited,
		CreatedAt:      time.Now().Format(time.RFC3339),
		Note:           "旧版保留在 source_dir；本目录用于按新 outline 重写，正文与进度从零开始。",
	}
	if err := writeJSON(filepath.Join(dstAbs, "meta", "book_version.json"), record); err != nil {
		return nil, err
	}
	inherited = append(inherited, "meta/book_version.json")

	res := &Result{
		SourceDir:      srcAbs,
		TargetDir:      dstAbs,
		Version:        version,
		Inherited:      inherited,
		SourcePhase:    srcPhase,
		SourceChapters: srcChapters,
		SourceWords:    srcWords,
	}
	if out := opts.Stdout; out != nil {
		fmt.Fprintf(out, "已创建新版本 %s：%s\n", version, dstAbs)
		fmt.Fprintf(out, "旧版保留：%s（%s，%d 章 / %d 字）\n", srcAbs, srcPhase, srcChapters, srcWords)
		fmt.Fprintf(out, "继承：%s\n", strings.Join(inherited, "、"))
	}
	return res, nil
}

func nextVersion(srcDir string) string {
	prev := readVersion(srcDir)
	max := 1
	if strings.HasPrefix(prev, "v") {
		var n int
		if _, err := fmt.Sscanf(prev, "v%d", &n); err == nil && n > max {
			max = n
		}
	}
	return fmt.Sprintf("v%d", max+1)
}

func readVersion(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "meta", "book_version.json"))
	if err != nil {
		return ""
	}
	var rec versionRecord
	if json.Unmarshal(data, &rec) != nil {
		return ""
	}
	return rec.Version
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("fork: 创建目录失败：%w", err)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return fmt.Errorf("fork: 读取 %s 失败：%w", src, err)
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		return fmt.Errorf("fork: 写入 %s 失败：%w", dst, err)
	}
	return nil
}

func writeJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("fork: 创建目录失败：%w", err)
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("fork: 写入 %s 失败：%w", path, err)
	}
	return nil
}

// Command 是 `ainovel-cli fork` 子命令入口。
// 用法：fork <source-dir> <target-dir> [--label v2] [--no-contract] [--outline prompt.md]
func Command(args []string) int {
	opts := Options{CopyContract: true, Stdout: os.Stdout}
	var positional []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--label":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "fork: --label 缺少值")
				return 1
			}
			opts.Label = args[i+1]
			i++
		case "--no-contract":
			opts.CopyContract = false
		case "--outline", "--prompt-file":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "fork: --outline 缺少值")
				return 1
			}
			opts.OutlinePath = args[i+1]
			i++
		case "-h", "--help":
			fmt.Fprintln(os.Stdout, "用法：ainovel-cli fork <source-dir> <target-dir> [--label v2] [--no-contract] [--outline prompt.md]")
			return 0
		default:
			if strings.HasPrefix(args[i], "-") {
				fmt.Fprintf(os.Stderr, "fork: 未知参数 %s\n", args[i])
				return 1
			}
			positional = append(positional, args[i])
		}
	}
	if len(positional) != 2 {
		fmt.Fprintln(os.Stderr, "fork: 需要 <source-dir> <target-dir>")
		return 1
	}
	opts.SourceDir = positional[0]
	opts.TargetDir = positional[1]
	if _, err := Run(opts); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
