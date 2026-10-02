package llmcontract

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/voocel/agentcore"
)

// scriptModel 依次返回预设输出，用于驱动 Execute 的自愈循环。
type scriptModel struct {
	baseModel
	steps []string
	calls int
	modes []int // 每次调用时 messages 的长度
}

func (m *scriptModel) Generate(_ context.Context, msgs []agentcore.Message, _ []agentcore.ToolSpec, _ ...agentcore.CallOption) (*agentcore.LLMResponse, error) {
	m.modes = append(m.modes, len(msgs))
	step := m.steps[len(m.steps)-1]
	if m.calls < len(m.steps) {
		step = m.steps[m.calls]
	}
	m.calls++
	return &agentcore.LLMResponse{
		Message: agentcore.Message{
			Role: agentcore.RoleAssistant,
			Content: []agentcore.ContentBlock{
				agentcore.TextBlock(step),
			},
		},
	}, nil
}

func countContract() Contract {
	return Contract{
		Name: "unit_test",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"count": map[string]any{"type": "integer"},
			},
			"required": []any{"count"},
		},
	}
}

// 持续违约的模型必须被自愈轮数上限截断，而不是无限循环。
func TestExecuteStopsAtMaxCorrections(t *testing.T) {
	model := &scriptModel{steps: []string{"not json at all"}}
	var got *Failure
	_, err := Execute(context.Background(), model, Request[map[string]any]{
		Contract:       countContract(),
		SystemPrompt:   "s",
		Payload:        "p",
		MaxCorrections: 3,
	})
	if !errors.As(err, &got) {
		t.Fatalf("应返回 *Failure，实际 %v", err)
	}
	if got.Kind != FailureContract {
		t.Errorf("耗尽轮数属契约失败，实际 Kind=%s", got.Kind)
	}
	// 1 次首调 + 3 轮自愈。
	if model.calls != 4 {
		t.Errorf("应调用 4 次模型，实际 %d", model.calls)
	}
	if !strings.Contains(got.Error(), "3") {
		t.Errorf("错误信息应说明轮数上限：%v", got)
	}
}

// 未显式配置时使用默认上限。
func TestExecuteUsesDefaultMaxCorrections(t *testing.T) {
	model := &scriptModel{steps: []string{"nope"}}
	_, err := Execute(context.Background(), model, Request[map[string]any]{
		Contract:     countContract(),
		SystemPrompt: "s",
		Payload:      "p",
	})
	var got *Failure
	if !errors.As(err, &got) {
		t.Fatalf("应返回 *Failure，实际 %v", err)
	}
	if want := DefaultMaxCorrections + 1; model.calls != want {
		t.Errorf("默认应调用 %d 次模型，实际 %d", want, model.calls)
	}
}

// 上限内成功则不触发失败路径。
func TestExecuteSucceedsWithinBudget(t *testing.T) {
	model := &scriptModel{steps: []string{"garbage", `{"count":7}`}}
	out, err := Execute(context.Background(), model, Request[map[string]any]{
		Contract:       countContract(),
		SystemPrompt:   "s",
		Payload:        "p",
		MaxCorrections: 3,
	})
	if err != nil {
		t.Fatalf("第二轮修复应成功：%v", err)
	}
	if got := out["count"]; got != float64(7) {
		t.Errorf("结果未正确解码：%v", out)
	}
	if model.calls != 2 {
		t.Errorf("应调用 2 次模型，实际 %d", model.calls)
	}
}

// Correction hook 必须能看到耗尽上限那一次的反馈：运维需要知道"第几轮、哪一层失败"，
// 而不只是"最终失败了"。因此 hook 在上限判定之前触发。
func TestExecuteReportsFinalCorrectionBeforeGivingUp(t *testing.T) {
	model := &scriptModel{steps: []string{"bad"}}
	var attempts []int
	_, _ = Execute(context.Background(), model, Request[map[string]any]{
		Contract:       countContract(),
		SystemPrompt:   "s",
		Payload:        "p",
		MaxCorrections: 2,
		Hooks: Hooks{
			Correction: func(c Correction) { attempts = append(attempts, c.Attempt) },
		},
	})
	// MaxCorrections=2 → 3 次调用、3 次回调（最后一次即耗尽上限的那轮）。
	want := []int{1, 2, 3}
	if len(attempts) != len(want) {
		t.Fatalf("Correction 回调次数 %v，期望 %v", attempts, want)
	}
	for i := range want {
		if attempts[i] != want[i] {
			t.Errorf("第 %d 次回调 Attempt=%d，期望 %d", i, attempts[i], want[i])
		}
	}
	if model.calls != len(want) {
		t.Errorf("应调用 %d 次模型，实际 %d", len(want), model.calls)
	}
}
