// Package llmretry 是直接模型调用共用的请求层重试内核：仅重试模型适配器
// 明确标记为 retryable 的错误，遵守 Retry-After/指数退避，并经 ToolProgress
// 把进度送入既有工作台观察链。账户、鉴权、权限等终止错误会立即返回；
// retryable 错误持续重试，生命周期只由 context 控制。
package llmretry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/voocel/agentcore"
)

const maxRetryDelay = 60 * time.Second

// DefaultMaxElapsed 是请求层重试的最长窗口。可重试错误（429/5xx/网络抖动）
// 持续出现时，最多重试这么久；超过即放弃，把错误交回上层裁定。
//
// 为什么需要上限：余额不足、额度耗尽这类 429 在适配器里同样标记为 retryable，
// 没有窗口就会每分钟重试一次直到进程被杀，表面上像"卡死"，实际是无意义的消耗。
const DefaultMaxElapsed = 10 * time.Minute

// Generator 是请求重试所需的最小模型接口。
type Generator interface {
	Generate(context.Context, []agentcore.Message, []agentcore.ToolSpec, ...agentcore.CallOption) (*agentcore.LLMResponse, error)
}

// Event 描述一次即将发生的请求重试。
type Event struct {
	Attempt int
	Delay   time.Duration
	Err     error
}

// Config 配置重试的可观测信息，不改变重试语义。
type Config struct {
	Agent   string
	OnRetry func(Event)
	// MaxElapsed 覆盖 DefaultMaxElapsed：0 用默认 10 分钟，负值表示不限
	// （仅测试或需要长期等待的外部场景使用）。
	MaxElapsed time.Duration
}

// Generate 调用 model.Generate。retryable 错误退避后持续重试，直到成功或
// context 结束；非 retryable 错误立即返回。
func Generate(ctx context.Context, model Generator, cfg Config, messages []agentcore.Message, opts ...agentcore.CallOption) (*agentcore.LLMResponse, error) {
	maxElapsed := cfg.MaxElapsed
	if maxElapsed == 0 {
		maxElapsed = DefaultMaxElapsed
	}
	start := time.Now()
	// expired 判定统一走这里：负值表示不限，避免每个分支重复写条件。
	expired := func() bool {
		return maxElapsed > 0 && time.Since(start) >= maxElapsed
	}
	for retry := 1; ; retry++ {
		resp, err := model.Generate(ctx, messages, nil, opts...)
		if err == nil {
			return resp, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || !isRetryable(err) {
			return nil, err
		}
		if expired() {
			return nil, exhausted(err, maxElapsed)
		}

		delay := retryDelay(err, retry-1)
		if maxElapsed > 0 {
			if remaining := maxElapsed - time.Since(start); delay > remaining {
				delay = remaining
			}
		}
		event := Event{Attempt: retry, Delay: delay, Err: err}
		if cfg.OnRetry != nil {
			cfg.OnRetry(event)
		}
		meta, _ := json.Marshal(struct {
			DelayMS int64 `json:"retry_delay_ms"`
		}{DelayMS: delay.Milliseconds()})
		agentcore.ReportToolProgress(ctx, agentcore.ProgressPayload{
			Kind:    agentcore.ProgressRetry,
			Agent:   cfg.Agent,
			Attempt: retry,
			Message: err.Error(),
			Meta:    meta,
		})
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
		if expired() {
			return nil, exhausted(err, maxElapsed)
		}
	}
}

// exhausted 包装放弃重试的原因，保留原始错误供错误分类与日志使用。
func exhausted(err error, maxElapsed time.Duration) error {
	return fmt.Errorf("持续重试 %s 仍失败，已放弃: %w", maxElapsed, err)
}

func isRetryable(err error) bool {
	var retryable agentcore.RetryableError
	return errors.As(err, &retryable) && retryable.Retryable()
}

func retryDelay(err error, attempt int) time.Duration {
	var hinter agentcore.RetryHinter
	if errors.As(err, &hinter) {
		if delay := hinter.RetryAfter(); delay > 0 {
			if delay > maxRetryDelay {
				return maxRetryDelay
			}
			return delay
		}
	}
	delay := time.Second
	for i := 0; i < attempt && delay < maxRetryDelay; i++ {
		delay *= 2
	}
	if delay > maxRetryDelay {
		return maxRetryDelay
	}
	return delay
}
