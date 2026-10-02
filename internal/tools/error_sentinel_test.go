package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/voocel/ainovel-cli/internal/errs"
)

// 工具层错误必须可被 errors.Is 分流
//
// llmcontract 靠 errors.Is 判断某类失败是否值得把错误原文反馈给模型继续自愈，
// 因此每个参数/前置校验都要带哨兵。早前 save_review 与 save_volume_summary 共 20 余处
// 校验错误没带哨兵，按 errors.Is(err, errs.ErrToolArgs) 分流的调用方识别不出它们，
// 于是这些错误直接终止调用而不是进入自愈循环。
//
// 这里用机械扫描钉住，而不是靠 review 时的自觉。

// mustSentinel 列出工具返回给模型的全部哨兵。工具层不得新增分类外的错误类别。
var mustSentinel = []error{
	errs.ErrToolArgs,
	errs.ErrToolPrecondition,
	errs.ErrToolConflict,
	errs.ErrStoreRead,
	errs.ErrStoreWrite,
	errs.ErrPhaseTransition,
	errs.ErrFlowTransition,
}

// sentinelNames 把哨兵集合转成可子串匹配的名字表。
func sentinelNames() []string {
	names := make([]string, 0, len(mustSentinel))
	for _, s := range mustSentinel {
		names = append(names, s.Error())
	}
	return names
}

// TestToolErrorsAlwaysCarrySentinel 扫描 tools 包内所有面向模型的错误构造点，
// 要求 fmt.Errorf 必须包装已知哨兵。
func TestToolErrorsAlwaysCarrySentinel(t *testing.T) {
	entries, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("未扫描到任何文件，glob 是否失效？")
	}
	names := sentinelNames()

	var offenders []string
	for _, name := range entries {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for lineNo, line := range strings.Split(string(src), "\n") {
			trimmed := strings.TrimSpace(line)
			if !strings.HasPrefix(trimmed, "fmt.Errorf(") {
				continue
			}
			if strings.Contains(line, "errs.Err") || strings.Contains(line, "sentinel") {
				continue // 走 newToolError 或已显式包装
			}
			if !strings.Contains(trimmed, "err") && !strings.Contains(trimmed, "%w") {
				// 不包装任何东西的错误：静态文案校验，必须显式带哨兵。
				offenders = append(offenders, fmt.Sprintf("%s:%d 无哨兵且未包装原始错误 -> %s",
					name, lineNo+1, trimmed))
				continue
			}
			matched := false
			for _, sentinel := range names {
				if strings.Contains(trimmed, sentinel) {
					matched = true
					break
				}
			}
			if !matched {
				offenders = append(offenders, fmt.Sprintf("%s:%d 包装了原始错误但无分类哨兵 -> %s",
					name, lineNo+1, trimmed))
			}
		}
	}
	if len(offenders) > 0 {
		t.Fatalf("工具层错误缺少哨兵（errors.Is 无法分流）：\n  %s", strings.Join(offenders, "\n  "))
	}
}
