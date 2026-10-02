package host

import (
	"strings"

	storepkg "github.com/voocel/ainovel-cli/internal/store"
)

// ReplaySessions 扫 meta/sessions/agents/*.jsonl，
// 把每条 assistant 消息的 usage 重新累加到 tracker。返回回填条数。
//
// 调用约束：仅在 meta/usage.json 缺失时调用一次回填。
// 日常持久化走 SaveNow / autoSaveLoop。
//
// 会话文件的发现、命名解析与 jsonl 解析都在 SessionStore 内完成——
// 这一层只做累加与成本计算，不认识磁盘布局。
//
// 精度依赖见 store.UsageRecord 注释的三级降级——第 3 级（Usage 和 _meta 都缺）
// 在更老日志或上游异常时才会触发。
func (t *UsageTracker) ReplaySessions(st *storepkg.Store) (int, error) {
	if t == nil {
		return 0, nil
	}
	return st.Sessions.ReplayUsage(func(rec storepkg.UsageRecord) bool {
		t.accumulate(agentRoleName(rec.AgentName), rec.Provider, rec.Model, rec.Usage)
		return true
	})
}

// agentRoleName 把 subagent 名字归一到 role 名。
// architect_short/mid/long 都归到 architect；其他原样返回。
func agentRoleName(agentName string) string {
	if strings.HasPrefix(agentName, "architect_") {
		return "architect"
	}
	return agentName
}
