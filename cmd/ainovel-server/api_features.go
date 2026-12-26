package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/voocel/ainovel-cli/internal/bootstrap"
	"github.com/voocel/ainovel-cli/internal/compliance"
	"github.com/voocel/ainovel-cli/internal/diag"
	"github.com/voocel/ainovel-cli/internal/entry/bookfork"
	"github.com/voocel/ainovel-cli/internal/host"
	"github.com/voocel/ainovel-cli/internal/host/exp"
	"github.com/voocel/ainovel-cli/internal/host/imp"
	"github.com/voocel/ainovel-cli/internal/host/sim"
	"github.com/voocel/ainovel-cli/internal/host/style"
	storepkg "github.com/voocel/ainovel-cli/internal/store"
)

type chapterDTO struct {
	Chapter   int    `json:"chapter"`
	Title     string `json:"title"`
	Words     int    `json:"words"`
	Completed bool   `json:"completed"`
}

func (p *Project) Chapters() ([]chapterDTO, error) {
	st := storepkg.NewStore(p.OutputDir())
	progress, err := st.Progress.Load()
	if err != nil {
		return nil, err
	}
	out := []chapterDTO{}
	if progress == nil {
		return out, nil
	}
	chs := append([]int(nil), progress.CompletedChapters...)
	sort.Ints(chs)
	for _, ch := range chs {
		title := ""
		if sum, err := st.Summaries.LoadSummary(ch); err == nil && sum != nil {
			title = sum.Title
		}
		words := 0
		if progress.ChapterWordCounts != nil {
			words = progress.ChapterWordCounts[ch]
		}
		out = append(out, chapterDTO{Chapter: ch, Title: title, Words: words, Completed: true})
	}
	return out, nil
}

func (p *Project) Verify(ctx context.Context) (any, error) {
	return p.withHostValue(func(h *host.Host) (any, error) {
		res, err := h.Verify(ctx)
		if err != nil {
			return nil, err
		}
		blocking := 0
		if res.Report != nil {
			blocking = len(res.Report.BlockingFindings())
		}
		return map[string]any{
			"markdown": res.Markdown,
			"blocking": blocking,
			"drifted":  res.Drifted,
			"report":   res.Report,
		}, nil
	})
}

func (p *Project) Sync(ctx context.Context, checkOnly bool) (any, error) {
	if checkOnly {
		chs, err := p.SyncCheck()
		if err != nil {
			return nil, err
		}
		return map[string]any{"check_only": true, "chapters": chs}, nil
	}
	return p.withHostValue(func(h *host.Host) (any, error) {
		res, err := h.SyncChapterRevisions(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"changed":  res.Changed,
			"applied":  res.Applied,
			"analyses": res.Analyses,
		}, nil
	})
}

func (p *Project) Export(ctx context.Context, req exportRequest) (any, error) {
	opts := exp.Options{
		From: req.From, To: req.To, Overwrite: req.Overwrite, Force: req.Force,
	}
	switch strings.ToLower(strings.TrimSpace(req.Format)) {
	case "", "txt":
		opts.Format = exp.FormatTXT
	case "epub":
		opts.Format = exp.FormatEPUB
	default:
		return nil, fmt.Errorf("不支持的导出格式：%s（仅支持 txt / epub）", req.Format)
	}
	if strings.TrimSpace(req.Path) != "" {
		// Web 只允许写到本书输出目录内，禁止路径穿越覆盖任意服务器文件。
		root := p.OutputDir()
		rel := filepath.Clean(strings.TrimSpace(req.Path))
		if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("导出路径必须是书目录内的相对路径")
		}
		opts.OutPath = filepath.Join(root, rel)
	}
	return p.withHostValue(func(h *host.Host) (any, error) {
		res, err := h.Export(ctx, opts)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"path": res.Path, "chapters": res.Chapters, "bytes": res.Bytes, "skipped": res.Skipped,
		}, nil
	})
}

type exportRequest struct {
	Format    string `json:"format"`
	Path      string `json:"path"`
	From      int    `json:"from"`
	To        int    `json:"to"`
	Overwrite bool   `json:"overwrite"`
	Force     bool   `json:"force"`
}

func (p *Project) Reopen(direction string) error {
	return p.withHost(func(h *host.Host) error {
		if err := h.Reopen(direction); err != nil {
			return err
		}
		p.publishState()
		return nil
	})
}

func (p *Project) Rework(action string, start, end int) (any, error) {
	return p.withHostValue(func(h *host.Host) (any, error) {
		switch action {
		case "plan":
			plan, err := h.ReworkPlanFor(start, end)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"start_chapter": plan.StartChapter, "end_chapter": plan.EndChapter,
				"total": plan.Total, "rewritable_max": plan.RewritableMax,
			}, nil
		case "start":
			pass, err := h.StartReworkPass(start, end)
			if err != nil {
				return nil, err
			}
			p.setState(stateRunning)
			p.publishState()
			return map[string]any{"rework_pass": pass}, nil
		case "status":
			pass, err := h.ReworkStatus()
			if err != nil {
				return nil, err
			}
			return map[string]any{"rework_pass": pass}, nil
		case "stop":
			pass, err := h.StopReworkPass()
			if err != nil {
				return nil, err
			}
			return map[string]any{"rework_pass": pass}, nil
		default:
			return nil, fmt.Errorf("未知 rework 动作：%s（支持 plan/start/status/stop）", action)
		}
	})
}

func deaiPlanDTO(plan host.DeaiPlan) map[string]any {
	cands := make([]map[string]any, 0, len(plan.Candidates))
	for _, c := range plan.Candidates {
		cands = append(cands, map[string]any{
			"chapter": c.Chapter, "overall": c.Report.Overall,
		})
	}
	scanned := make([]map[string]any, 0, len(plan.Scanned))
	for _, c := range plan.Scanned {
		scanned = append(scanned, map[string]any{"chapter": c.Chapter, "overall": c.Report.Overall})
	}
	return map[string]any{
		"start_chapter": plan.StartChapter, "end_chapter": plan.EndChapter,
		"all": plan.All, "threshold": plan.Threshold,
		"scanned": scanned, "candidates": cands,
	}
}

func (p *Project) Deai(ctx context.Context, action string, start, end int, all bool, chapters []int) (any, error) {
	return p.withHostValue(func(h *host.Host) (any, error) {
		switch action {
		case "plan":
			plan, err := h.DeaiPlanFor(start, end, all)
			if err != nil {
				return nil, err
			}
			return deaiPlanDTO(plan), nil
		case "start":
			if len(chapters) == 0 {
				plan, err := h.DeaiPlanFor(start, end, all)
				if err != nil {
					return nil, err
				}
				for _, c := range plan.Candidates {
					chapters = append(chapters, c.Chapter)
				}
			}
			if len(chapters) == 0 {
				return nil, fmt.Errorf("没有需要打磨的章节")
			}
			prog, err := h.StartDeai(chapters)
			if err != nil {
				return nil, err
			}
			p.setState(stateRunning)
			p.publishState()
			return map[string]any{"chapters": chapters, "pending_rewrites": prog.PendingRewrites}, nil
		case "report":
			if start <= 0 {
				start = 1
			}
			if end < start {
				return nil, fmt.Errorf("范围非法：%d-%d", start, end)
			}
			rows := []map[string]any{}
			for ch := start; ch <= end; ch++ {
				history, err := h.AIFlavorHistory(ch)
				if err != nil {
					return nil, err
				}
				if len(history) == 0 {
					continue
				}
				last := history[len(history)-1]
				row := map[string]any{"chapter": ch, "overall": last.Overall}
				if len(history) >= 2 {
					row["previous_overall"] = history[len(history)-2].Overall
				}
				rows = append(rows, row)
			}
			return map[string]any{"rows": rows}, nil
		default:
			return nil, fmt.Errorf("未知 deai 动作：%s（支持 plan/start/report）", action)
		}
	})
}

func (p *Project) Rules(ctx context.Context, action, era, word string) (any, error) {
	switch action {
	case "list":
		snap, err := p.withHostValue(func(h *host.Host) (any, error) {
			return h.UserRulesSnapshot()
		})
		return snap, err
	case "sweep", "check":
		return p.withHostValue(func(h *host.Host) (any, error) {
			res, err := h.SweepRules()
			if err != nil {
				return nil, err
			}
			return res, nil
		})
	case "era":
		if strings.TrimSpace(era) == "" {
			return nil, fmt.Errorf("需要指定朝代")
		}
		return p.withHostValue(func(h *host.Host) (any, error) {
			return h.LoadEraProposalsFromTable(era)
		})
	case "propose":
		if strings.TrimSpace(era) == "" {
			return nil, fmt.Errorf("需要指定朝代")
		}
		return p.withHostValue(func(h *host.Host) (any, error) {
			return h.GenerateEraProposals(era)
		})
	case "proposals":
		return p.withHostValue(func(h *host.Host) (any, error) {
			return h.EraProposals()
		})
	case "adopt":
		if strings.TrimSpace(word) == "" {
			return nil, fmt.Errorf("需要指定要采纳的词")
		}
		return p.withHostValue(func(h *host.Host) (any, error) {
			return h.AdoptEraProposal(word)
		})
	case "reject":
		if strings.TrimSpace(word) == "" {
			return nil, fmt.Errorf("需要指定要否决的词")
		}
		return p.withHostValue(func(h *host.Host) (any, error) {
			if err := h.RejectEraProposal(word); err != nil {
				return nil, err
			}
			return map[string]any{"rejected": word}, nil
		})
	default:
		return nil, fmt.Errorf("未知 rules 动作：%s（支持 list/sweep/era/propose/proposals/adopt/reject）", action)
	}
}

func (p *Project) Compliance(action, platform, reason string) (any, error) {
	st := storepkg.NewStore(p.OutputDir())
	action = strings.TrimSpace(action)
	switch action {
	case "check", "recheck":
		if action == "recheck" {
			// 平台通常不告知驳回原因：失败记录只记平台和作者自己的猜测/备注（可空），
			// 复检重点是对比上一次报告，标出新增/已消除的风险项。
			if _, err := compliance.RecordFailure(st, platform, reason); err != nil {
				return nil, err
			}
		}
		prev, _ := compliance.LoadReport(st)
		report, err := compliance.Check(st, platform)
		if err != nil {
			return nil, err
		}
		report.Comparison = compliance.Compare(prev, report)
		if err := compliance.SaveReport(st, report); err != nil {
			return nil, err
		}
		failures, _ := compliance.LoadFailures(st)
		return map[string]any{
			"report": report, "markdown": compliance.RenderMarkdown(report),
			"failures": failures,
		}, nil
	case "fail":
		failures, err := compliance.RecordFailure(st, platform, reason)
		if err != nil {
			return nil, err
		}
		return map[string]any{"failures": failures}, nil
	case "history":
		failures, err := compliance.LoadFailures(st)
		if err != nil {
			return nil, err
		}
		report, _ := compliance.LoadReport(st)
		return map[string]any{"failures": failures, "report": report}, nil
	default:
		return nil, fmt.Errorf("未知 compliance 动作：%s（支持 check/fail/recheck/history）", action)
	}
}

func (p *Project) Diagnostics() diag.Report {
	return diag.Analyze(storepkg.NewStore(p.OutputDir()))
}

func (p *Project) CoCreate(ctx context.Context, action string, history []host.CoCreateMessage, draft, text string) (any, error) {
	return p.withHostValue(func(h *host.Host) (any, error) {
		switch action {
		case "pause":
			if !h.PauseForCoCreate() {
				return nil, fmt.Errorf("当前无法进入阶段共创（已完结或已在共创中）")
			}
			return map[string]any{"ok": true}, nil
		case "chat":
			if strings.TrimSpace(text) == "" {
				return nil, fmt.Errorf("请输入内容")
			}
			history = append(history, host.CoCreateMessage{Role: "user", Content: text})
			reply, err := h.StageCoCreateStream(ctx, history, func(_, _ string) {})
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"message": reply.Message, "prompt": reply.Prompt,
				"ready": reply.Ready, "suggestions": reply.Suggestions, "raw": reply.Raw,
			}, nil
		case "resume":
			if strings.TrimSpace(draft) == "" {
				return nil, fmt.Errorf("共创草稿为空")
			}
			if err := h.ResumeFromCoCreate(draft); err != nil {
				return nil, err
			}
			p.setState(stateRunning)
			p.publishState()
			return map[string]any{"ok": true}, nil
		case "cancel":
			h.CancelCoCreate()
			return map[string]any{"ok": true}, nil
		default:
			return nil, fmt.Errorf("未知 cocreate 动作：%s（支持 pause/chat/resume/cancel）", action)
		}
	})
}

func resolveProjectPath(p *Project, path string) string {
	path = strings.TrimSpace(path)
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(p.Dir, path)
}

func (p *Project) Simulate(ctx context.Context, mode, source string) (any, error) {
	return p.withHostValue(func(h *host.Host) (any, error) {
		var events any
		var err error
		switch mode {
		case "simulate":
			dir := resolveProjectPath(p, source)
			if strings.TrimSpace(dir) == "" {
				dir = filepath.Join(p.Dir, "simulate")
			}
			ch, e := h.SimulateFrom(ctx, dir)
			if e != nil {
				return nil, e
			}
			events, err = collectSim(ch)
		case "style":
			dir := resolveProjectPath(p, source)
			if strings.TrimSpace(dir) == "" {
				dir = filepath.Join(p.Dir, "simulate")
			}
			ch, e := h.StyleSkills(ctx, dir)
			if e != nil {
				return nil, e
			}
			events, err = collectStyle(ch)
		case "import":
			if strings.TrimSpace(source) == "" {
				return nil, fmt.Errorf("需要指定画像文件路径")
			}
			ch, e := h.ImportSimulationProfile(ctx, resolveProjectPath(p, source))
			if e != nil {
				return nil, e
			}
			events, err = collectSim(ch)
		default:
			return nil, fmt.Errorf("未知 simulate 模式：%s", mode)
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{"events": events}, nil
	})
}

func collectSim(ch <-chan sim.Event) ([]map[string]any, error) {
	out := []map[string]any{}
	for ev := range ch {
		item := map[string]any{
			"time": ev.Time, "stage": string(ev.Stage),
			"current": ev.Current, "total": ev.Total, "message": ev.Message,
		}
		if ev.Err != nil {
			item["error"] = ev.Err.Error()
		}
		out = append(out, item)
	}
	return out, nil
}

func collectStyle(ch <-chan style.Event) ([]map[string]any, error) {
	out := []map[string]any{}
	for ev := range ch {
		item := map[string]any{
			"time": ev.Time, "stage": string(ev.Stage),
			"current": ev.Current, "total": ev.Total, "message": ev.Message,
		}
		if ev.Err != nil {
			item["error"] = ev.Err.Error()
		}
		out = append(out, item)
	}
	return out, nil
}

func (p *Project) ImportNovel(ctx context.Context, req importRequest) (any, error) {
	return p.withHostValue(func(h *host.Host) (any, error) {
		opts := imp.Options{
			SourcePath: resolveProjectPath(p, req.Path), AutoConfirm: req.AutoConfirm,
			StoryResolution: req.Story, ContinueAfter: req.ContinueAfter,
			Guidance: req.Guidance, AcceptSegmentation: req.Accept,
		}
		ch, err := h.ImportFrom(ctx, opts)
		if err != nil {
			return nil, err
		}
		out := []map[string]any{}
		for ev := range ch {
			item := map[string]any{
				"time": ev.Time, "stage": string(ev.Stage), "current": ev.Current,
				"total": ev.Total, "message": ev.Message, "level": ev.Level,
				"key": ev.Key, "continued": ev.Continued,
			}
			if ev.Err != nil {
				item["error"] = ev.Err.Error()
			}
			out = append(out, item)
		}
		return map[string]any{
			"events": out, "resume_hint": h.ImportResumeHint(),
		}, nil
	})
}

type importRequest struct {
	Path          string `json:"path"`
	AutoConfirm   bool   `json:"auto_confirm"`
	Story         string `json:"story"`
	ContinueAfter bool   `json:"continue_after"`
	Guidance      string `json:"guidance"`
	Accept        bool   `json:"accept"`
}

func (r *Registry) ForkProject(sourceID string, req forkRequest) (any, error) {
	src, err := r.get(sourceID)
	if err != nil {
		return nil, err
	}
	targetID := strings.TrimSpace(req.ID)
	if targetID == "" {
		targetID = sourceID + "-v2"
	}
	if strings.ContainsAny(targetID, `/\`) || targetID == "." || targetID == ".." {
		return nil, fmt.Errorf("项目 id 非法：%q", targetID)
	}
	projectDir := filepath.Join(r.root, targetID)
	targetStore := filepath.Join(projectDir, "output", "novel")
	opts := bookfork.Options{
		SourceDir: src.OutputDir(), TargetDir: targetStore, Label: req.Label,
		CopyContract: !req.NoContract,
	}
	if strings.TrimSpace(req.Outline) != "" {
		promptPath := filepath.Join(projectDir, "prompt.md")
		if err := os.MkdirAll(projectDir, 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(promptPath, []byte(req.Outline), 0o644); err != nil {
			return nil, err
		}
		opts.OutlinePath = promptPath
	}
	res, err := bookfork.Run(opts)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id": targetID, "version": res.Version, "target_dir": res.TargetDir,
		"inherited": res.Inherited,
	}, nil
}

type forkRequest struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Outline    string `json:"outline"`
	NoContract bool   `json:"no_contract"`
}

func (p *Project) Models(ctx context.Context) (any, error) {
	return p.withHostValue(func(h *host.Host) (any, error) {
		cfg := h.ModelConfiguration()
		providers := make([]map[string]any, 0, len(cfg.Providers))
		for _, prov := range cfg.Providers {
			models := make([]map[string]any, 0, len(prov.Models))
			for _, m := range prov.Models {
				row := map[string]any{"name": m.Name, "context_window": m.ContextWindow}
				if m.JSONSchema != nil {
					row["json_schema"] = *m.JSONSchema
				}
				models = append(models, row)
			}
			providers = append(providers, map[string]any{
				"name": prov.Name, "type": prov.Type, "api": prov.API, "base_url": prov.BaseURL,
				"models": models, "has_api_key": prov.HasAPIKey, "api_key_hint": prov.APIKeyHint,
				"requires_api_key": prov.RequiresAPIKey,
			})
		}
		presets := make([]map[string]any, 0)
		for _, preset := range bootstrap.ProviderPresets() {
			presets = append(presets, map[string]any{
				"name": preset.Name, "label": preset.Label, "base_url": preset.BaseURL,
				"need_type": preset.NeedType, "api_key_optional": preset.APIKeyOptional,
			})
		}
		roles := []string{"default", "writer", "polisher", "editor", "architect_short", "architect_long",
			"revision", "simulate", "style_skills", "era_proposal", "import_segment", "import_analyze", "import_synthesize"}
		roleInfo := []map[string]any{}
		for _, role := range roles {
			prov, model, ok := h.CurrentModelSelection(role)
			if !ok {
				continue
			}
			roleInfo = append(roleInfo, map[string]any{
				"role": role, "provider": prov, "model": model,
				"thinking": h.CurrentThinking(role), "inherited_from": h.InheritedFrom(role),
			})
		}
		return map[string]any{
			"providers": providers, "default_provider": cfg.DefaultProvider,
			"default_model": cfg.DefaultModel, "config_path": cfg.ConfigPath, "roles": roleInfo,
			"presets": presets,
		}, nil
	})
}

type configureModelRequest struct {
	Provider     string                  `json:"provider"`
	Type         string                  `json:"type"`
	API          string                  `json:"api"`
	BaseURL      string                  `json:"base_url"`
	Models       []bootstrap.ModelConfig `json:"models"`
	Renames      []host.ModelRename      `json:"renames"`
	APIKeyAction string                  `json:"api_key_action"`
	APIKey       string                  `json:"api_key"`
	ModelTest    string                  `json:"test_model"`
	TestOnly     bool                    `json:"test_only"`
}

func (p *Project) ConfigureModel(ctx context.Context, req configureModelRequest) (any, error) {
	return p.withHostValue(func(h *host.Host) (any, error) {
		action := host.APIKeyAction(strings.TrimSpace(req.APIKeyAction))
		if action == "" {
			action = host.APIKeyKeep
		}
		draft := host.ModelConfigurationDraft{
			Provider: req.Provider, Type: req.Type, API: req.API, BaseURL: req.BaseURL,
			Models: req.Models, Renames: req.Renames, APIKeyAction: action, APIKey: req.APIKey,
		}
		if req.TestOnly {
			modelName := strings.TrimSpace(req.ModelTest)
			if modelName == "" {
				return nil, fmt.Errorf("测试连接需要指定模型")
			}
			if err := h.TestModelConnection(ctx, draft, modelName); err != nil {
				return nil, err
			}
			return map[string]any{"ok": true, "tested": true, "model": modelName}, nil
		}
		if strings.TrimSpace(req.ModelTest) != "" {
			if err := h.TestModelConnection(ctx, draft, req.ModelTest); err != nil {
				return nil, err
			}
		}
		if err := h.ConfigureModels(draft); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})
}

func (r *Registry) registerFeatureRoutes(mux *http.ServeMux) {
	project := func(w http.ResponseWriter, req *http.Request) (*Project, bool) {
		p, err := r.get(req.PathValue("id"))
		if err != nil {
			writeErr(w, http.StatusNotFound, err)
			return nil, false
		}
		return p, true
	}
	resp := func(w http.ResponseWriter, v any, err error) {
		if err != nil {
			writeErr(w, http.StatusConflict, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "data": v})
	}

	mux.HandleFunc("GET /api/projects/{id}/chapters", func(w http.ResponseWriter, req *http.Request) {
		p, ok := project(w, req)
		if !ok {
			return
		}
		list, err := p.Chapters()
		resp(w, map[string]any{"chapters": list}, err)
	})
	mux.HandleFunc("POST /api/projects/{id}/verify", func(w http.ResponseWriter, req *http.Request) {
		p, ok := project(w, req)
		if !ok {
			return
		}
		v, err := p.Verify(req.Context())
		resp(w, v, err)
	})
	mux.HandleFunc("POST /api/projects/{id}/sync", func(w http.ResponseWriter, req *http.Request) {
		p, ok := project(w, req)
		if !ok {
			return
		}
		var body struct {
			Check bool `json:"check"`
		}
		_ = decodeBody(w, req, &body)
		v, err := p.Sync(req.Context(), body.Check)
		resp(w, v, err)
	})
	mux.HandleFunc("POST /api/projects/{id}/export", func(w http.ResponseWriter, req *http.Request) {
		p, ok := project(w, req)
		if !ok {
			return
		}
		var body exportRequest
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		v, err := p.Export(req.Context(), body)
		resp(w, v, err)
	})
	mux.HandleFunc("POST /api/projects/{id}/reopen", func(w http.ResponseWriter, req *http.Request) {
		p, ok := project(w, req)
		if !ok {
			return
		}
		var body struct {
			Direction string `json:"direction"`
		}
		_ = decodeBody(w, req, &body)
		err := p.Reopen(body.Direction)
		resp(w, map[string]any{"ok": true}, err)
	})
	mux.HandleFunc("POST /api/projects/{id}/rework", func(w http.ResponseWriter, req *http.Request) {
		p, ok := project(w, req)
		if !ok {
			return
		}
		var body struct {
			Action string `json:"action"`
			Start  int    `json:"start"`
			End    int    `json:"end"`
		}
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		v, err := p.Rework(body.Action, body.Start, body.End)
		resp(w, v, err)
	})
	mux.HandleFunc("POST /api/projects/{id}/deai", func(w http.ResponseWriter, req *http.Request) {
		p, ok := project(w, req)
		if !ok {
			return
		}
		var body struct {
			Action   string `json:"action"`
			Start    int    `json:"start"`
			End      int    `json:"end"`
			All      bool   `json:"all"`
			Chapters []int  `json:"chapters"`
		}
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		v, err := p.Deai(req.Context(), body.Action, body.Start, body.End, body.All, body.Chapters)
		resp(w, v, err)
	})
	mux.HandleFunc("POST /api/projects/{id}/rules", func(w http.ResponseWriter, req *http.Request) {
		p, ok := project(w, req)
		if !ok {
			return
		}
		var body struct {
			Action string `json:"action"`
			Era    string `json:"era"`
			Word   string `json:"word"`
		}
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		v, err := p.Rules(req.Context(), body.Action, body.Era, body.Word)
		resp(w, v, err)
	})
	mux.HandleFunc("POST /api/projects/{id}/compliance", func(w http.ResponseWriter, req *http.Request) {
		p, ok := project(w, req)
		if !ok {
			return
		}
		var body struct {
			Action   string `json:"action"`
			Platform string `json:"platform"`
			Reason   string `json:"reason"`
		}
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		v, err := p.Compliance(body.Action, body.Platform, body.Reason)
		resp(w, v, err)
	})
	mux.HandleFunc("GET /api/projects/{id}/diag", func(w http.ResponseWriter, req *http.Request) {
		p, ok := project(w, req)
		if !ok {
			return
		}
		resp(w, p.Diagnostics(), nil)
	})
	mux.HandleFunc("POST /api/projects/{id}/cocreate", func(w http.ResponseWriter, req *http.Request) {
		p, ok := project(w, req)
		if !ok {
			return
		}
		var body struct {
			Action  string                 `json:"action"`
			History []host.CoCreateMessage `json:"history"`
			Draft   string                 `json:"draft"`
			Text    string                 `json:"text"`
		}
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		v, err := p.CoCreate(req.Context(), body.Action, body.History, body.Draft, body.Text)
		resp(w, v, err)
	})
	mux.HandleFunc("POST /api/projects/{id}/simulate", func(w http.ResponseWriter, req *http.Request) {
		p, ok := project(w, req)
		if !ok {
			return
		}
		var body struct {
			Mode   string `json:"mode"`
			Source string `json:"source"`
		}
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		v, err := p.Simulate(req.Context(), body.Mode, body.Source)
		resp(w, v, err)
	})
	mux.HandleFunc("POST /api/projects/{id}/import", func(w http.ResponseWriter, req *http.Request) {
		p, ok := project(w, req)
		if !ok {
			return
		}
		var body importRequest
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		v, err := p.ImportNovel(req.Context(), body)
		resp(w, v, err)
	})
	mux.HandleFunc("POST /api/projects/{id}/fork", func(w http.ResponseWriter, req *http.Request) {
		p, ok := project(w, req)
		if !ok {
			return
		}
		var body forkRequest
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		v, err := r.ForkProject(p.ID, body)
		resp(w, v, err)
	})
	mux.HandleFunc("GET /api/projects/{id}/models", func(w http.ResponseWriter, req *http.Request) {
		p, ok := project(w, req)
		if !ok {
			return
		}
		v, err := p.Models(req.Context())
		resp(w, v, err)
	})
	mux.HandleFunc("POST /api/projects/{id}/configure-model", func(w http.ResponseWriter, req *http.Request) {
		p, ok := project(w, req)
		if !ok {
			return
		}
		var body configureModelRequest
		if err := decodeBody(w, req, &body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		v, err := p.ConfigureModel(req.Context(), body)
		resp(w, v, err)
	})
}
