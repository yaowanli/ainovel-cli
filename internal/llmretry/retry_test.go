package llmretry

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/voocel/agentcore"
)

func TestRetryDelayCapsWithoutOverflow(t *testing.T) {
	if got := retryDelay(nil, 10_000); got != maxRetryDelay {
		t.Fatalf("retryDelay = %s, want %s", got, maxRetryDelay)
	}
	if got := retryDelay(nil, 3); got != 8*time.Second {
		t.Fatalf("retryDelay = %s, want 8s", got)
	}
}

type retryableFake struct {
	calls int
	err   error
}

func (m *retryableFake) Generate(context.Context, []agentcore.Message, []agentcore.ToolSpec, ...agentcore.CallOption) (*agentcore.LLMResponse, error) {
	m.calls++
	return nil, m.err
}

type fakeRetryableErr struct{}

func (fakeRetryableErr) Error() string   { return "429 insufficient balance" }
func (fakeRetryableErr) Retryable() bool { return true }

// TestGenerateStopsAfterMaxElapsed 锁定：可重试错误不会无限重试，
// 超过窗口后返回包装错误，调用方能进入失败裁定而不是永远每分钟重试。
func TestGenerateStopsAfterMaxElapsed(t *testing.T) {
	m := &retryableFake{err: fakeRetryableErr{}}
	start := time.Now()
	_, err := Generate(context.Background(), m, Config{MaxElapsed: 80 * time.Millisecond}, nil)
	if err == nil {
		t.Fatal("超过窗口应返回错误")
	}
	if !errors.Is(err, fakeRetryableErr{}) {
		t.Fatalf("应保留原始错误链: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("应在窗口附近放弃，实际 %s", elapsed)
	}
	if m.calls > 3 {
		t.Fatalf("窗口内不应反复请求，实际 %d 次", m.calls)
	}
}

// TestGenerateNegativeMaxElapsedDisablesWindow 保留测试用的"不限窗口"语义。
func TestGenerateNegativeMaxElapsedDisablesWindow(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	m := &retryableFake{err: fakeRetryableErr{}}
	_, err := Generate(ctx, m, Config{MaxElapsed: -1}, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("应由 context 终止，得到: %v", err)
	}
}
