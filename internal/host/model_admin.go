package host

import (
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/voocel/agentcore"
	"github.com/voocel/ainovel-cli/internal/agents"
	"github.com/voocel/ainovel-cli/internal/bootstrap"
)

// ── 模型管理 ──

func (h *Host) ConfiguredProviders() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	providers := make([]string, 0, len(h.cfg.Providers))
	for name := range h.cfg.Providers {
		providers = append(providers, name)
	}
	sort.Strings(providers)
	return providers
}

func (h *Host) ConfiguredModels(provider string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cfg.CandidateModels(provider)
}

func (h *Host) CurrentModelSelection(role string) (string, string, bool) {
	return h.models.CurrentSelection(role)
}

// InheritedFrom 返回角色生效的继承来源（"default"/父角色名）；显式配置时为空串。
func (h *Host) InheritedFrom(role string) string {
	return h.models.InheritedFrom(role)
}

func (h *Host) SwitchModel(role, provider, model string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if provider == "" || model == "" {
		return fmt.Errorf("provider and model are required")
	}
	role = strings.ToLower(strings.TrimSpace(role))
	if role == "" {
		role = "default"
	}
	if err := h.models.Swap(role, provider, model); err != nil {
		return err
	}
	if role == "default" {
		h.cfg.Provider = provider
		h.cfg.ModelName = model
	} else {
		if h.cfg.Roles == nil {
			h.cfg.Roles = make(map[string]bootstrap.RoleConfig)
		}
		rc := h.cfg.Roles[role]
		rc.Provider = provider
		rc.Model = model
		h.cfg.Roles[role] = rc
	}
	// 换模型不改动已存的推理强度意图：只在下发时按新模型能力钳制。
	// 只往目标配置层写选择字段：目标层可能只是项目级覆盖，不能把上层合并出的
	// 其它 Provider 凭证整份复制进来（多项目服务端每本书各有一份配置层）。
	if h.configPath != "" {
		if err := bootstrap.UpdateConfig(h.configPath, func(target *bootstrap.Config) error {
			if role == "default" {
				target.Provider = provider
				target.ModelName = model
				return nil
			}
			if target.Roles == nil {
				target.Roles = make(map[string]bootstrap.RoleConfig)
			}
			rc := target.Roles[role]
			rc.Provider = provider
			rc.Model = model
			target.Roles[role] = rc
			return nil
		}); err != nil {
			slog.Warn("保存配置失败", "module", "host", "err", err)
		}
	}
	h.applyThinkingLocked(role)
	// 切到未登记模型时打一行 warn，提示用户走了 128k 兜底——长篇容易被提前压缩。
	logRole := role
	if logRole == "" {
		logRole = "default"
	}
	window, source := h.cfg.ResolveContextWindow(provider, model)
	bootstrap.LogContextWindowChoice(logRole, model, window, source)

	// 无常驻上下文需要联动:writer/architect/editor 的 ContextManager 走
	// ContextManagerFactory,下次 spawn 自动按新模型窗口重建。

	h.emitEvent(Event{
		Time:     time.Now(),
		Category: "SYSTEM",
		Summary:  fmt.Sprintf("模型已切换：%s → %s/%s", role, provider, model),
		Level:    "info",
	})
	return nil
}

// concreteThinkingRoles 是可应用推理强度的具体子代理，与 agents.ApplyThinking 一一对应。
//
// 只列"有能量体"的角色：architect / writer / editor 是配置继承的父角色，没有自己的
// subagent，对它们下发的强度要展开成继承它的具体角色（见 thinkingChildrenOf）。
// 调 default 时按 concreteThinkingRoles 逐个重新应用。
var concreteThinkingRoles = []string{"architect_short", "architect_long", "writer", "polisher", "editor"}

// thinkingChildrenOf 返回继承链上经过 role 的具体子代理。
// 用于 /model 对父角色下发推理强度时展开到真正会调用模型的子代理。
func thinkingChildrenOf(role string) []string {
	var out []string
	for _, leaf := range concreteThinkingRoles {
		for cur, hop := bootstrap.RoleParent(leaf), 0; cur != "" && hop <= 16; cur, hop = bootstrap.RoleParent(cur), hop+1 {
			if cur == role {
				out = append(out, leaf)
				break
			}
		}
	}
	return out
}

// CurrentThinking 返回某角色当前生效的推理强度原始串（供 /model 面板同步当前值）。
func (h *Host) CurrentThinking(role string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cfg.ResolveReasoningEffort(strings.ToLower(strings.TrimSpace(role)))
}

func (h *Host) AvailableThinking(role string) []agentcore.ThinkingLevel {
	h.mu.Lock()
	model := h.models.ForRole(strings.ToLower(strings.TrimSpace(role)))
	h.mu.Unlock()
	return agents.AvailableThinkingForModel(model)
}

// resolveThinkingForRoleLocked 计算某角色实际生效的推理强度：取其原始意图
// （ResolveReasoningEffort：角色级 → 顶层默认），再按该角色当前模型的能力钳制。
// 钳制只发生在这条“生效路径”上，不回写配置——存储始终保留用户的原始意图。
func (h *Host) resolveThinkingForRoleLocked(role string) agentcore.ThinkingLevel {
	parsed, _ := agents.ParseThinkingLevel(h.cfg.ResolveReasoningEffort(role))
	resolved, _ := agents.ResolveThinkingForModel(h.models.ForRole(role), parsed)
	return resolved
}

// applyThinkingLocked 把生效强度下发给 live agent；每个角色各按自己的模型钳制。
func (h *Host) applyThinkingLocked(role string) {
	if h.thinkingApplier == nil {
		return
	}
	role = strings.ToLower(strings.TrimSpace(role))
	if role == "" || role == "default" {
		for _, r := range concreteThinkingRoles {
			h.thinkingApplier(r, h.resolveThinkingForRoleLocked(r))
		}
		return
	}
	// 父角色没有自己的 subagent：下发到继承它的具体角色，各自按自己的
	// ResolveReasoningEffort（自身显式 > 父角色 > 顶层默认）重新解析。
	if children := thinkingChildrenOf(role); len(children) > 0 {
		for _, r := range children {
			h.thinkingApplier(r, h.resolveThinkingForRoleLocked(r))
		}
		return
	}
	h.thinkingApplier(role, h.resolveThinkingForRoleLocked(role))
}

// SetRoleThinking 设置某角色（或 default）的推理强度：校验→持久化→联动 live agent→事件。
// 镜像 SwitchModel 的结构；与模型选择正交，可单独调整。level 为空 = 不覆盖（继承）。
func (h *Host) SetRoleThinking(role, level string) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	parsed, err := agents.ParseThinkingLevel(level)
	if err != nil {
		return err
	}
	role = strings.ToLower(strings.TrimSpace(role))
	if role == "" {
		role = "default"
	}
	// 存储保留原始意图：直接持久化用户选定的强度，钳制只在下发(applyThinkingLocked)时按模型能力发生。
	if role == "default" {
		h.cfg.ReasoningEffort = string(parsed)
	} else {
		if h.cfg.Roles == nil {
			h.cfg.Roles = make(map[string]bootstrap.RoleConfig)
		}
		rc := h.cfg.Roles[role]
		rc.ReasoningEffort = string(parsed)
		h.cfg.Roles[role] = rc
	}
	if h.configPath != "" {
		if err := bootstrap.UpdateConfig(h.configPath, func(target *bootstrap.Config) error {
			if role == "default" {
				target.ReasoningEffort = string(parsed)
				return nil
			}
			if target.Roles == nil {
				target.Roles = make(map[string]bootstrap.RoleConfig)
			}
			rc := target.Roles[role]
			rc.ReasoningEffort = string(parsed)
			target.Roles[role] = rc
			return nil
		}); err != nil {
			slog.Warn("保存配置失败", "module", "host", "err", err)
		}
	}

	// 联动 live：具体角色直接应用；default 则遍历各具体角色按 ResolveReasoningEffort 重新应用
	// （已被角色级覆盖的保留自身，未覆盖的吃上新默认）。
	h.applyThinkingLocked(role)

	logRole := role
	if logRole == "" {
		logRole = "default"
	}
	shown := string(parsed)
	if shown == "" {
		shown = "默认(继承)"
	}
	h.emitEvent(Event{
		Time:     time.Now(),
		Category: "SYSTEM",
		Summary:  fmt.Sprintf("推理强度已切换：%s → %s", logRole, shown),
		Level:    "info",
	})
	return nil
}

// roleModel 返回按角色解析的模型：继承链解析 + provider failover + 用量按角色记账。
// 所有"辅助 LLM 调用点"（Arbiter / 规则归一化 / 时代术语 / 共创 / 仿写 / 风格 skill /
// 修订分析）都应经这里取模型，避免硬编码 models.Default 导致无法按角色配模型。
func (h *Host) roleModel(role string) agentcore.ChatModel {
	model := h.models.ForRoleWithFailover(role, func(ev bootstrap.FailoverEvent) {
		slog.Warn("provider 切换", "module", "model", "role", ev.Role,
			"reason", ev.Reason,
			"from", ev.FromProvider+"/"+ev.FromModel,
			"to", ev.ToProvider+"/"+ev.ToModel,
			"err", ev.Err)
	})
	return newUsageTrackedModel(model, role, h.usage.Record)
}
