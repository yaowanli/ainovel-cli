package host

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/voocel/ainovel-cli/internal/compliance"
	"github.com/voocel/ainovel-cli/internal/host/exp"
	storepkg "github.com/voocel/ainovel-cli/internal/store"
)

// ComplianceDir 是不启动 Engine 的离线投稿合规自检入口，供 CLI --compliance 使用。
// 只读工作区并落盘 meta/compliance.json / .md。
func ComplianceDir(ctx context.Context, dir, platform string) (*compliance.Report, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	h, err := offlineHost(dir)
	if err != nil {
		return nil, err
	}
	prev, _ := compliance.LoadReport(h.store)
	report, err := compliance.Check(h.store, platform)
	if err != nil {
		return nil, err
	}
	report.Comparison = compliance.Compare(prev, report)
	if err := compliance.SaveReport(h.store, report); err != nil {
		return nil, fmt.Errorf("保存合规报告失败：%w", err)
	}
	return report, nil
}

// VerifyDir 是不启动 Engine 的离线书级验收入口，供 CLI --verify 与脚本使用。
// 只读工作区文件并在 meta/ 下落盘 BookCheck 报告。
func VerifyDir(ctx context.Context, dir string) (*VerifyResult, error) {
	h, err := offlineHost(dir)
	if err != nil {
		return nil, err
	}
	return h.Verify(ctx)
}

// ExportDir 是不启动 Engine 的离线导出入口，供 CLI --export 与 CI 使用。
func ExportDir(ctx context.Context, dir string, opts exp.Options) (*exp.Result, error) {
	h, err := offlineHost(dir)
	if err != nil {
		return nil, err
	}
	return h.Export(ctx, opts)
}

func offlineHost(dir string) (*Host, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, fmt.Errorf("未指定书目录（可用 --dir 指定，或确认配置中的 output 目录）")
	}
	info, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("书目录不存在：%s", dir)
		}
		return nil, fmt.Errorf("无法访问书目录 %s：%w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("书目录不是目录：%s", dir)
	}
	if _, err := os.Stat(filepath.Join(dir, "meta", "progress.json")); err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("不是有效的书工作区（缺少 meta/progress.json）：%s", dir)
		}
		return nil, fmt.Errorf("无法读取工作区进度文件：%w", err)
	}
	return &Host{store: storepkg.NewStore(dir)}, nil
}
