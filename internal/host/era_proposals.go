package host

import (
	"sync/atomic"

	"context"
	"fmt"
	"github.com/voocel/ainovel-cli/internal/llmretry"
	"log/slog"
	"strings"
	"time"

	"github.com/voocel/ainovel-cli/internal/rules"
	storepkg "github.com/voocel/ainovel-cli/internal/store"
	"github.com/voocel/ainovel-cli/internal/userrules"
)

// ── 时代提案 ──

func (h *Host) GenerateEraProposals(era string) (*storepkg.EraProposalDoc, error) {
	return h.generateEraProposals(h.runCtx, era)
}

// eraProposeTimeout 给单次候选生成封顶。声明为 var 而非 const，是为了让测试能把
// 它缩到毫秒级——看门狗逻辑必须能被真实测到，而不是靠代码审读相信它对。
// 与 userRulesBuildTimeout 同量级：
// 归一化整本大纲时用 3 分钟，候选表只有一个朝代、输出更小，但推理模型可能
// 在思考阶段烧很久，故同取 3 分钟——超时应显式报错，不允许无限转圈。
var eraProposeTimeout = 3 * time.Minute

// GenerateEraProposalsAsync 起 goroutine 生成候选并流式吐事件。
//
// channel 容量与 /style-skills 一致：够缓冲一次突发，goroutine 不会因为
// TUI 还没开始消费而阻塞退出。
func (h *Host) GenerateEraProposalsAsync(ctx context.Context, era string) (<-chan EraProposalEvent, error) {
	if err := h.acquireExclusive("生成时代术语候选"); err != nil {
		return nil, err
	}
	// 独占取消：Ctrl+C / 关闭时登记取消入口，避免另一个独占作业插进来。
	cancel := func() {}
	h.mu.Lock()
	h.exclusiveCancel = cancel
	h.mu.Unlock()
	_ = ctx

	ch := make(chan EraProposalEvent, 8)
	// emit 分两类处理，因为两者的失败后果完全不同：
	//
	//   - 过程事件（开始/思考/重试）：满了就丢。丢一条重试提示只是少一行日志，
	//     不影响结论，用户仍能从「已用时」判断还在动。
	//   - 终态事件（done/error）：必须送达。丢了它面板就永远停在运行态，
	//     用户看到的是彻底卡死、且没有任何报错——这正是最初那个 bug 的形态。
	//
	// 此前两者共用一个 default 丢弃的发送，缓冲仅 8：连续重试就能塞满它，
	// 紧跟着的终态被丢掉。终态改为限时阻塞发送。
	var dropped atomic.Int64
	emitProgress := func(stage EraStage, msg string, err error) {
		select {
		case ch <- EraProposalEvent{Time: time.Now(), Stage: stage, Message: msg, Err: err}:
		default:
			if n := dropped.Add(1); n == 1 || n%50 == 0 {
				slog.Warn("时代术语候选过程事件被丢弃（面板消费不及）",
					"module", "rules", "era", era, "已丢弃", n)
			}
		}
	}
	emitTerminal := func(stage EraStage, msg string, err error) {
		ev := EraProposalEvent{Time: time.Now(), Stage: stage, Message: msg, Err: err}
		select {
		case ch <- ev:
			return
		default:
		}
		// 缓冲满：留出余量等消费者，若仍无空间则放弃本次终态并记账——
		// 宁可留下可查的痕迹，也不无声卡死。
		select {
		case ch <- ev:
		case <-time.After(5 * time.Second):
			slog.Error("时代术语候选终态事件投递失败，面板可能停在运行态",
				"module", "rules", "era", era, "stage", stage, "已丢弃过程事件", dropped.Load())
		}
	}

	go func() {
		defer func() {
			cancel()
			h.releaseExclusive()
			close(ch)
		}()

		// 终态只发一次，且由「看门狗」与「实际调用」竞争决定谁先到。
		err := runWatchdoged(eraProposeTimeout, func(ctx context.Context) error {
			emitProgress(EraStageStart, "正在请求模型生成「"+era+"」的时代称谓候选", nil)
			emitProgress(EraStageLLM, "模型思考中（这一阶段通常最慢，几十秒到数分钟）", nil)

			doc, err := h.generateEraProposalsRetry(ctx, era, func(ev llmretry.Event) {
				emitProgress(EraStageRetry, fmt.Sprintf("第 %d 次重试（等待 %s 后）：%s",
					ev.Attempt, ev.Delay.Round(time.Second), ev.Err), nil)
			})
			if err != nil {
				return err
			}
			if len(doc.Proposals) == 0 {
				return errNoProposals
			}
			low := 0
			for _, p := range doc.Proposals {
				if p.Confidence == "low" {
					low++
				}
			}
			emitProgress(EraStageDone, fmt.Sprintf(
				"已生成 %d 条候选（其中 %d 条模型自报 low 把握）。\n"+
					"候选尚未生效，需逐条审阅：\n"+
					"  /rules proposals     查看（low 把握排在最前）\n"+
					"  /rules adopt <词>    采纳为生效规则\n"+
					"  /rules reject <词>   否决\n"+
					"这些是模型依据「%s」生成的、未经核实；采纳后命中会被强制改写正文，务必自己过一遍。",
				len(doc.Proposals), low, doc.Era), nil)
			return nil
		})
		if err != nil {
			emitTerminal(EraStageError, "生成失败", err)
		}
	}()

	return ch, nil
}

func (h *Host) generateEraProposals(ctx context.Context, era string) (*storepkg.EraProposalDoc, error) {
	return h.generateEraProposalsRetry(ctx, era, nil)
}

// LoadEraProposalsFromTable 从内置静态时代称谓表产出候选，不调用 LLM。
//
// 这是 /rules era 的路径，也是首选路径：静态表可审阅、可版本管理、零延迟零费用，
// 且不会因模型思考预算耗尽而失败（实测 LLM 路径慢且不稳）。朝代参数只用于标注，
// 表本身覆盖多个朝代，采纳哪几条由用户逐条定。
func (h *Host) LoadEraProposalsFromTable(era string) (*storepkg.EraProposalDoc, error) {
	table := h.bundle.References.EraTerminology
	if strings.TrimSpace(table) == "" {
		return nil, fmt.Errorf("本书题材包内没有时代称谓对照表（era-terminology.md）；" +
			"该表目前只内置于 history 题材包，可用 /config 把 style 设为 history")
	}
	doc, err := userrules.LoadEraProposalsFromTable(userrules.EraStaticTable{Content: table}, era)
	if err != nil {
		return nil, err
	}
	if err := h.store.EraProposals.Save(doc); err != nil {
		return nil, err
	}
	return doc, nil
}

func (h *Host) generateEraProposalsRetry(ctx context.Context, era string, onRetry func(llmretry.Event)) (*storepkg.EraProposalDoc, error) {
	gen := userrules.NewEraGenerator(h.roleModel("era_proposal"))
	if onRetry != nil {
		gen = gen.WithRetryReporter(func(attempt int, delay time.Duration, err error) {
			onRetry(llmretry.Event{Attempt: attempt, Delay: delay, Err: err})
		})
	}
	doc, err := gen.Generate(ctx, era)
	if err != nil {
		return nil, err
	}
	if err := h.store.EraProposals.Save(doc); err != nil {
		return nil, err
	}
	return doc, nil
}

// EraProposals 返回当前候选表（可能为 nil，表示尚未生成）。
func (h *Host) EraProposals() (*storepkg.EraProposalDoc, error) {
	return h.store.EraProposals.Load()
}

// PendingEraProposals 返回待裁决候选，low 把握排在前面。
func (h *Host) PendingEraProposals() ([]storepkg.EraProposal, error) {
	doc, err := h.store.EraProposals.Load()
	if err != nil {
		return nil, err
	}
	return userrules.PendingProposals(doc), nil
}

// AdoptEraProposal 把一条候选写入生效规则。
func (h *Host) AdoptEraProposal(banned string) (rules.TermCorrection, error) {
	return userrules.AdoptProposal(h.store, banned)
}

// RejectEraProposal 否决一条候选。
func (h *Host) RejectEraProposal(banned string) error {
	return userrules.RejectProposal(h.store, banned)
}

// ReworkPlan 是一次 /rework 启动前的可读摘要，供 TUI 二次确认。
