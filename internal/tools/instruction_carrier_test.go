package tools

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// 指令载体的单一所有权
//
// 发往模型的指令只允许有一个来源：assets/prompts/*.md（可被 OverridePrompt
// 覆盖、能做 eval A/B、可集中审阅）。工具返回 JSON 只放事实。
//
// 早前指令散在三个地方——embed 的 prompt、Go 字符串里的 Description()、
// 以及工具返回值里的 next_step / next_action / _usage。后两者的问题不是风格：
//   - 无法被 eval 覆盖，改行为必须改 Go 代码并重编译
//   - 模型无法从结构上区分哪条是事实、哪条是对自己的命令
//     （最糟的是 novel_context 把用法说明塞进 episodic_memory 容器内层，
//      与事实数据同层，模型无从分辨）
// 所以这里用机械检查把它们钉住，而不是靠 review 时的自觉。

// forbiddenReturnKeys 是工具返回体里不允许出现的键。
var forbiddenReturnKeys = []string{
	"next_step",
	"next_action",
	"_usage",
	"instruction",
	"instructions",
	"hint",
	"reminder",
	"note",
	"usage_note",
	"guidance",
}

// TestToolReturnsCarryNoInstructionKeys 机械扫描 tools 包源码，
// 禁止把指令塞进工具返回体。
func TestToolReturnsCarryNoInstructionKeys(t *testing.T) {
	entries, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("未扫描到任何文件，glob 是否失效？")
	}

	var offenders []string
	for _, name := range entries {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		text := string(src)
		for _, key := range forbiddenReturnKeys {
			// 只抓"作为 JSON key 写入返回体"的形式，即引号紧跟冒号。
			pattern := `"` + key + `":`
			for lineNo, line := range strings.Split(text, "\n") {
				if !strings.Contains(line, pattern) {
					continue
				}
				// 排除类型定义/测试辅助里的同名字段声明。
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "json:") {
					continue
				}
				offenders = append(offenders, name+":"+strconv.Itoa(lineNo+1)+" -> "+trimmed)
			}
		}
	}
	if len(offenders) > 0 {
		t.Fatalf("工具返回体夹带指令（应移到 assets/prompts/）：\n  %s", strings.Join(offenders, "\n  "))
	}
}
