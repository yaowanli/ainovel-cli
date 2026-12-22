package host

import (
	"context"
	"fmt"
	"strings"

	"github.com/voocel/ainovel-cli/internal/host/exp"
	storepkg "github.com/voocel/ainovel-cli/internal/store"
)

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
	if strings.TrimSpace(dir) == "" {
		return nil, fmt.Errorf("未指定书目录（可用 --dir 指定，或确认配置中的 output 目录）")
	}
	return &Host{store: storepkg.NewStore(dir)}, nil
}
