# ainovel-server

一个进程管理多本 AI 小说，对外提供 REST + SSE 控制面，附带一个零构建的单页前端。

它是 ainovel-cli 的**第三个入口**（前两个是 TUI 与 headless），复用同一套
`host.Host` 创作内核，不改动引擎逻辑。

## 为什么能一个进程跑多本书

`host.Host` 的三个关键性质让这件事不需要重写引擎：

| 性质 | 位置 | 对多项目的意义 |
| --- | --- | --- |
| 事实层是文件系统，`OutputDir` 是运行时字段 | `internal/bootstrap/config.go`（`OutputDir string json:"-"`） | 每本书一个绝对路径的 store，`internal/eval/runner.go` 已经在用它跑隔离用例 |
| 控制面是显式方法 | `StartPrepared` / `Resume` / `Steer` / `Continue` / `SetAdvanceMode` / `AdvanceOneChapter` / `Abort` / `Snapshot` | REST 端点一一对应，无需解析 TUI 事件反推意图 |
| 事件面是 channel | `Events()` / `Stream()` / `Done()` | 直接转成 SSE；`Event.ID` + `Running()` 天然支持"同一调用原地更新" |

### 项目 ≠ workspace 子目录

上游的"一本书"是 **`{cwd}/output/novel`**，不是某个固定根目录下的子目录。用 TUI
在任意目录起书时，那本书的项目目录就是那个 cwd。因此服务端不假定"项目 = workspace
子目录"，而是 `workspace 子目录 ∪ 挂载项`：挂载表落在
`workspace/.ainovel-server.json`（点目录，不会被当成项目扫描），重启后仍生效。
`POST /api/projects/mount` 会自动识别 `<dir>/output/novel` 与"dir 本身即 store 根"
两种布局。

`internal/host/book_lock.go` 用 `flock` 对小说目录加跨进程独占锁——**同一目录
不可能被两个实例同时打开**（TUI 开着的时候服务端会拿到 `ErrBookInUse`，这正是
期望行为），不同目录则完全隔离。

## 相对上游的几处改动

都是**加性**的，不改既有行为，方便后续 rebase 上游：

1. `internal/bootstrap/configfile.go`
   - `LoadConfigFor(projectDir)`：把"项目级配置"从进程 cwd 换成显式目录。
   - `LoadConfigForLayers(baseDir, projectDir)`：三层合并
     `~/.ainovel/config.json` → `<baseDir>/.ainovel/config.json` → `<projectDir>/.ainovel/config.json`。
     服务端把自己的配置目录当基底，所有项目共享凭证与默认模型。
   - `UpdateConfig(path, mutate)`：只对目标配置层做覆盖字段补丁的原子写回，避免把合并后的上层凭证复制进项目层。
2. `internal/host/options.go`
   - `WithUserRulesOptions(rules.LoadOptions)`：用户规则来源目录可注入。
     默认的 `rules.DefaultOptions()` 绑定进程 cwd，一个进程 N 本书时必须按项目目录注入。
   - `WithConfigPath(path)`：模型/Provider 配置的写回目标可注入。
     多项目服务端按项目目录写回 `<projectDir>/.ainovel/config.json`；`SwitchModel` / `SetRoleThinking`
     只补丁默认模型、角色模型、推理强度字段，不复制其它 Provider 凭证。
3. `internal/bootstrap` / `internal/webui`
   - 内置 `opencode-go`、`opencode` Provider 及稳定 `x-opencode-session` 注入。
   - Web「模型」页支持多 Provider 预设新增/编辑、模型库编辑、按角色切换与连接测试；
     `/models` 额外返回 `presets` 与模型 `json_schema`，`/configure-model` 支持 `test_only`。

## 运行

```bash
go build -o ../bin/ainovel-server ./cmd/ainovel-server

# 在本仓库根目录启动（这里的 ./.ainovel/config.json 是所有项目的共享基底）
./bin/ainovel-server -workspace workspace -base . -addr 127.0.0.1:8787

# 跨域 / 加鉴权（两者都是显式开启，默认什么都不开）
./bin/ainovel-server -origin http://127.0.0.1:5173 -token $(openssl rand -hex 16)
```

参数：

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `-addr` | `127.0.0.1:8787` | HTTP 监听地址 |
| `-workspace` | `workspace` | 项目根目录，每本书一个子目录 |
| `-base` | `.` | 共享配置基底目录（其 `.ainovel/config.json` 对所有项目生效） |
| `-origin` | 空（仅同源） | 允许跨域的来源，逗号分隔。**不支持 `*`**：本服务无 CSRF 防护且能消耗 API 额度，通配等于把控制面敞开给任何网页 |
| `-token` | 空 | 启用后 `/api/*` 需带 `Authorization: Bearer <token>`（页面本身不校验） |
| `-v` | `false` | 调试日志 |

打开 <http://127.0.0.1:8787> 即是控制台。

## Web 控制台：模型 / Provider 使用说明

右侧切到「模型」标签页即可管理多供应商模型，无需改配置文件或重启：

1. **角色模型**：先选角色（`default` / `writer` / `editor` / `polisher` 等），再选 Provider 与该 Provider 下的模型，点「切换模型」立即热生效；界面会显示当前模型是继承哪个角色还是显式配置。推理强度用 `m-thinking` 输入框 + 「设置推理强度」单独设置。
2. **新增 Provider**：在「Provider 管理」顶部选预设（OpenRouter / Anthropic / Gemini / OpenAI / **OpenCode Go** / **OpenCode Console** / DeepSeek / Qwen / GLM / Grok / Ollama / Bedrock / Custom Proxy），点「新增」自动填入 `base_url` 和可编辑的 `provider key`。
3. **编辑/查看 Provider**：已配置的 Provider 以卡片列出（默认标记、模型数量、Key 脱敏提示、Base URL、模型名），点卡片载入表单；保存后列表即时刷新。
4. **模型库 JSON**：`models` 填 JSON 数组，每项至少 `{"name":"..."}`，可选 `context_window`、`json_schema`；例如：
   ```json
   [{"name":"glm-5.3","context_window":1000000},{"name":"kimi-k3","context_window":1048576}]
   ```
5. **API Key**：编辑已有 Provider 时留空 + `keep` 保持原值；输入新 Key 自动切到 `replace`；选 `clear` 清除。新 Provider 默认 `replace`，必填 Provider 不填 Key 会被拒绝保存。
6. **测试连接**：点「测试连接」使用当前表单草稿和列表第一个模型发最小请求，只测试不保存（`POST /configure-model` 带 `test_only:true`）。
7. **写回位置**：Provider 定义与模型选择写入当前书目录 `<projectDir>/.ainovel/config.json`；`<base>/.ainovel/config.json` 与 `~/.ainovel/config.json` 作为共享基底继承。切换默认模型只补丁 `provider`/`model` 字段，不复制基底里的其它凭证；手工改配置后需重启服务加载。

### OpenCode Go 配置

1. 「Provider 管理」预设选 **OpenCode Go（opencode-go）** → 「新增」，`base_url` 已默认为 `https://opencode.ai/inference/go/openai/v1`。
2. 填 OpenCode Console 创建的 API Key（`oc_sk_...`）。
3. `models JSON` 填所需模型，例如 `[{"name":"glm-5.3","context_window":1000000}]`；可用模型见 `https://opencode.ai/inference/go/v1/models`。
4. 点「保存 Provider」→ 回「角色模型」选择 `opencode-go` 和目标模型 → 「切换模型」。

服务端会自动为该 Provider 请求注入稳定 `x-opencode-session`（按书输出目录派生，重启不变；用户 `extra.headers` 显式配置优先）以及 `User-Agent: ainovel-cli/1.0`，无需手工填写请求头。

## HTTP API

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/health` | 存活与统计 |
| GET | `/api/projects` | 项目列表（附状态快照）= workspace 子目录 ∪ 挂载项 |
| POST | `/api/projects/mount` | 挂载已有书：`{id?, dir}`。`dir` 可为 TUI 工作目录（含 `output/novel`）或 store 根。不移动数据 |
| DELETE | `/api/projects/{id}/mount` | 取消挂载（不动磁盘） |
| POST | `/api/projects` | 新建项目：`{id?, prompt?, style?, model?, provider?, reasoning_effort?}`。`prompt` 非空则立即开写 |
| GET | `/api/projects/{id}` | 单项目状态快照 |
| POST | `/api/projects/{id}/start` | `{prompt}` 开新书并启动 |
| POST | `/api/projects/{id}/resume` | 从最近 checkpoint 恢复 |
| POST | `/api/projects/{id}/steer` | `{text}` 实时干预（运行中可用） |
| POST | `/api/projects/{id}/continue` | `{text}` 停机后继续 |
| POST | `/api/projects/{id}/abort` | 手动暂停引擎 |
| POST | `/api/projects/{id}/advance` | `{mode:"auto"\|"review"}` 切换推进模式 |
| POST | `/api/projects/{id}/next` | 逐章验收模式下放行一章 |
| POST | `/api/projects/{id}/model` | `{role,provider,model}` 或 `{role,thinking}` |
| GET | `/api/projects/{id}/events` | **SSE**：event / delta / clear / snapshot / error |
| GET | `/api/projects/{id}/chapters/{n}` | 章节正文 |
| GET | `/api/projects/{id}/sync-check` | 列出待 `/sync` 接纳的手工改动章节 |
| GET | `/api/projects/{id}/chapters` | 已完成章节目录（标题/字数） |
| POST | `/api/projects/{id}/verify` | 运行 BookCheck 验收并落盘报告 |
| POST | `/api/projects/{id}/sync` | `{check:true}` 检查手改，`{check:false}` 接纳手改 |
| POST | `/api/projects/{id}/export` | 导出 TXT/EPUB（格式、范围、覆盖、强制） |
| POST | `/api/projects/{id}/reopen` | 完结后重开并注入续写方向 |
| POST | `/api/projects/{id}/rework` | 逐章返工：`plan/start/status/stop` |
| POST | `/api/projects/{id}/deai` | AI 味扫描/入队打磨/前后对比 |
| POST | `/api/projects/{id}/rules` | 规则查看、全稿扫描、时代候选生成/采纳/否决 |
| POST | `/api/projects/{id}/compliance` | 投稿合规自检 / 失败记录 / 投稿失败复检 |
| GET | `/api/projects/{id}/diag` | 创作健康度诊断报告 |
| POST | `/api/projects/{id}/cocreate` | 阶段共创：`pause/chat/resume/cancel` |
| POST | `/api/projects/{id}/simulate` | 仿写画像 / 风格 skill / 画像导入 |
| POST | `/api/projects/{id}/import` | 外部小说语义导入 |
| POST | `/api/projects/{id}/fork` | 整本重写/版本分支 |
| GET | `/api/projects/{id}/models` | 脱敏模型配置、Provider（含模型库与 `json_schema`）、角色模型及可选 Provider `presets` |
| POST | `/api/projects/{id}/configure-model` | 新增/修改 Provider 与模型库；带 `test_only:true` + `test_model` 时仅测试连接不保存 |
| GET | `/api/events` | **SSE**：全部项目的快照变化（列表页只订阅这一路） |

所有控制类端点在引擎状态不允许时返回 `409` + 上游的原始中文错误文案——
门禁完全交给 `host.Host`，服务端不重复实现任何状态机。

## 事件泵与背压

`Host` 的 `events` 通道容量 100、`streamCh` 容量 256，且都是**丢最旧**语义
（`emitEvent` / `emitDelta` 里的 `default:` 分支）。所以每个项目有一个**专职泵
goroutine**（`Project.pump`）持续消费，再扇出给各 SSE 订阅者；每个订阅者独立
缓冲（512 条），满了丢自己的旧数据。慢浏览器不会反压到引擎。

## 占用检测（locked）

同一本书**不能**被两个实例同时驱动：上游 `internal/host/book_lock.go` 对 store 目录
持有跨进程 `flock` 独占锁，两个 Engine 会互相覆盖 checkpoint。服务端不去绕开这个
护栏，而是把它变成一个可观测状态：

- 快照里 `state=locked` + `holder: {kind, pid, name}`。`kind` 靠 `lsof` 反查持锁进程
  的可执行名得到（`server` / `cli` / `unknown`）——`flock` 本身不暴露持有者信息，
  `lsof` 不可用时退化为 `unknown`，但"被占用"这个事实不依赖它。
- 占用期间前端禁用全部控制按钮并显示占用者 PID；正文与进度照常可读（读的是磁盘事实）。
- 真正的接管仍然由上游裁决：这时任何控制端点都会拿到 `ErrBookInUse`。

注意 `kind=cli` 无法区分 TUI 与 headless——上游两者是同一个可执行文件。

## 已知取舍

- **不启用每本书的 `logs/*.log` 文件日志**。上游 `host.WithFileLog` 会替换
  **进程级** `slog` 默认 logger，多项目并发时后开的书会抢走先开的书的日志句柄，
  且 `Close()` 恢复的是过期 logger。服务端的可观测性由 SSE 事件流承担，
  slog 统一写 stderr。
- Web 端的 `/simulate`、`/style-skills`、`/import` 等长任务会同步等待完成并返回事件列表，
  不提供中途取消按钮；需要交互式进度面板时仍建议用 TUI。
- **启用 `-token` 时**：普通 API 必须带 `Authorization: Bearer <token>`；浏览器
  `EventSource` 不能自定义请求头，SSE 事件流支持 `?token=<token>` 查询参数，前端输入框
  会自动把它带上（token 会出现在该请求的 URL/访问日志里）。
- **重启即失忆**。服务端内存态（运行中的 Host）随进程退出消失，但**创作进度不会
  丢**——重启后对每个项目调 `/resume` 即可从 checkpoint 续跑。
