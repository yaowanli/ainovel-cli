package agents

import (
	"log/slog"

	"github.com/voocel/agentcore"
	corecontext "github.com/voocel/agentcore/context"
	"github.com/voocel/ainovel-cli/internal/bootstrap"
)

// contextManagerConfig 聚合 ContextManager 的全部配置参数。
type contextManagerConfig struct {
	Model            agentcore.ChatModel
	ContextWindow    int
	ReserveTokens    int
	Agent            string
	CommitProjected  bool
	Summary          *corecontext.FullSummaryConfig
	ToolMicrocompact *corecontext.ToolResultMicrocompactConfig
	ExtraStrategies  []corecontext.Strategy
}

func newContextManager(cfg contextManagerConfig) *corecontext.ContextEngine {
	var sc corecontext.FullSummaryConfig
	if cfg.Summary != nil {
		sc = *cfg.Summary
	}
	sc.Model = cfg.Model

	var tc corecontext.ToolResultMicrocompactConfig
	if cfg.ToolMicrocompact != nil {
		tc = *cfg.ToolMicrocompact
	}

	strategies := []corecontext.Strategy{
		corecontext.NewToolResultMicrocompact(tc),
		corecontext.NewLightTrim(lightTrimConfig(cfg)),
	}
	strategies = append(strategies, cfg.ExtraStrategies...)
	strategies = append(strategies, corecontext.NewFullSummary(sc))

	var commitStrategies []string
	if cfg.CommitProjected {
		commitStrategies = make([]string, len(strategies))
		for i, strategy := range strategies {
			commitStrategies[i] = strategy.Name()
		}
	}

	engine := corecontext.NewEngine(corecontext.EngineConfig{
		ContextWindow:    cfg.ContextWindow,
		ReserveTokens:    cfg.ReserveTokens,
		CommitStrategies: commitStrategies,
		Strategies:       strategies,
	})

	callback := contextRewriteCallback(cfg.Agent)
	engine.SetProjectHook(callback)
	engine.SetRecoverHook(callback)
	return engine
}

// roleContextProfile 描述 Architect / Editor 这类"单任务、多次读取"Worker 的压缩档案：
// 只清理旧的 novel_context 结果（落盘数据可随时重读），写工具结果与章节原文保留；
// 仍超限时用角色专属提示词做全量摘要。
type roleContextProfile struct {
	Agent           string
	KeepRecentReads int // 保留最近几次 novel_context 结果不清理
	Summary         corecontext.FullSummaryConfig
}

// newRoleContextManager 按当前模型窗口构建该档案的 ContextManager。
func newRoleContextManager(p roleContextProfile, model agentcore.ChatModel, window int, contextToolName string) *corecontext.ContextEngine {
	summary := p.Summary
	return newContextManager(contextManagerConfig{
		Model:           model,
		ContextWindow:   window,
		ReserveTokens:   bootstrap.CompactReserveTokens(window),
		Agent:           p.Agent,
		CommitProjected: true,
		ToolMicrocompact: &corecontext.ToolResultMicrocompactConfig{
			KeepRecent:      p.KeepRecentReads,
			MinResultTokens: 200,
			Classifier:      func(toolName string) bool { return toolName == contextToolName },
		},
		Summary: &summary,
	})
}

// lightTrimConfig 返回 LightTrim 参数。
//
// LightTrim 是零 LLM 成本的廉价级：只把超长文本块的头尾留下，中段截断。
// 它排在微压缩之后、store 级压缩之前，作用是先用零成本手段削掉大部分超额，
// 让真正需要重建上下文的 store_summary / full_summary 少触发、少花钱。
// 排在微压缩之后是有意的：微压缩清掉的是工具结果，剩下的长文本（Writer 自己的
// 草稿回显、超长 user 消息）正归它管，两者覆盖面不重叠。
func lightTrimConfig(cfg contextManagerConfig) corecontext.LightTrimConfig {
	trim := corecontext.LightTrimConfig{
		KeepRecent:    lightTrimKeepRecent,
		TextThreshold: lightTrimTextThreshold,
		PreserveHead:  lightTrimPreserveHead,
		PreserveTail:  lightTrimPreserveTail,
	}
	// Writer 的微压缩没有 classifier，会清掉所有 ≥MinResultTokens 的工具结果
	// （包括刚回读的章节正文）。它已经保护了最近若干条，这里把 LightTrim 的
	// 保护窗口对齐到同一量级，避免紧接着又把这几条截掉——那才是真的丢上下文。
	if cfg.ToolMicrocompact != nil && cfg.ToolMicrocompact.Classifier == nil {
		if cfg.ToolMicrocompact.KeepRecent > 0 {
			trim.KeepRecent = cfg.ToolMicrocompact.KeepRecent
		}
	}
	return trim
}

// LightTrim 参数。阈值取 agentcore 默认量级，writer 例外见 lightTrimConfig。
const (
	lightTrimKeepRecent    = 4
	lightTrimTextThreshold = 4000
	lightTrimPreserveHead  = 1200
	lightTrimPreserveTail  = 800
)

// contextRewriteCallback 创建上下文重写的日志回调。
// 新架构简化为只写 slog,不再写 runtime queue 和 UIEvent。
func contextRewriteCallback(agent string) func(corecontext.RewriteEvent) {
	return func(ev corecontext.RewriteEvent) {
		attrs := []any{
			"module", "context",
			"agent", agent,
			"reason", ev.Reason,
			"strategy", ev.Strategy,
			"committed", ev.Committed,
			"tokens_before", ev.TokensBefore,
			"tokens_after", ev.TokensAfter,
		}
		if info := ev.Info; info != nil {
			attrs = append(attrs,
				"msgs_before", info.MessagesBefore,
				"msgs_after", info.MessagesAfter,
				"compacted", info.CompactedCount,
				"kept", info.KeptCount,
				"duration_ms", info.Duration.Milliseconds(),
			)
		}
		slog.Warn("上下文重写", attrs...)
	}
}
