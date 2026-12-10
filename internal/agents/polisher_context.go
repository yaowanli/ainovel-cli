package agents

import (
	corecontext "github.com/voocel/agentcore/context"
)

const polisherSummarySystemPrompt = `你是小说打磨上下文摘要助手。请把 Polisher 与协调器的旧对话压缩为可继续打磨的检查点。

不要续写正文，不要评审章节质量，也不要补充未读原文或不存在的改动。
先在 <analysis>...</analysis> 中简要思考，再在 <summary>...</summary> 中输出摘要。`

const polisherSummaryPrompt = `将上面的打磨对话整理为结构化检查点，供另一个 Polisher 继续处理同一章。

使用以下格式：

## 当前任务
[目标章节、入队原因、本章需要重点处理的 AI 味类型]

## 约束
- [不得改动的事实：人名/时间线/因果/伏笔状态/角色决定；前向连续性锁定章]
- [风格约定与 term_corrections 中必须按 use 替换的项]

## 已改内容
- [逐处列出已完成的 edit_chapter/read_chapter 回读结果与修改意图，保留准确 old_string 所在句]

## 工具进度
- [最后一次 read_chapter / edit_chapter / check_consistency / commit_chapter 的结果]

## 下一步
1. [仍需修改的位置；若已改完则说明"去校验并提交"]`

const polisherUpdateSummaryPrompt = `将上面的新打磨对话合并到 <previous-summary> 中。

沿用原有格式，并遵守：
- 用最新的回读与工具结果更新"已改内容"和"工具进度"
- 保留仍有效的约束、事实锁定项与未解决的位置
- 已完成并提交的改动不要重复列
- 不得自行续写正文或修改约束`

const polisherTurnPrefixPrompt = `这是一个过长打磨轮次的前半部分，后半部分会原样保留。

只摘要理解后半部分必需的信息：目标章节与约束、已改位置、工具执行结果和剩余待改项。不得把未读内容写成已改事实。`

var polisherContextProfile = roleContextProfile{
	Agent:           "polisher",
	KeepRecentReads: 3,
	Summary: corecontext.FullSummaryConfig{
		SystemPrompt:        polisherSummarySystemPrompt,
		SummaryPrompt:       polisherSummaryPrompt,
		UpdateSummaryPrompt: polisherUpdateSummaryPrompt,
		TurnPrefixPrompt:    polisherTurnPrefixPrompt,
	},
}
