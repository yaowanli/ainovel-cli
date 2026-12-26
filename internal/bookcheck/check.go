package bookcheck

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/voocel/ainovel-cli/internal/domain"
	"github.com/voocel/ainovel-cli/internal/rules"
	"github.com/voocel/ainovel-cli/internal/store"
	"github.com/voocel/ainovel-cli/internal/stylestat"
)

// Result 是一次检查的完整产物：机读报告 + 人读 markdown。
type Result struct {
	Report   *domain.BookCheckReport
	Markdown string
}

// CountWords 统计正文有效字数：去除空白后的 rune 数（含章标题与标点）。
func CountWords(content string) int {
	n := 0
	for _, r := range content {
		if !unicode.IsSpace(r) {
			n++
		}
	}
	return n
}

// CheckBook 对全部已完成章节做全量书级检查。
// 纯只读：不修改任何 store 状态；调用方决定是否把报告落盘。
func CheckBook(st *store.Store, cfg Config) (*domain.BookCheckReport, error) {
	cfg = cfg.Normalize()
	progress, err := st.Progress.Load()
	if err != nil {
		return nil, fmt.Errorf("bookcheck: load progress: %w", err)
	}
	report := &domain.BookCheckReport{
		GeneratedAt: time.Now().Format(time.RFC3339),
		Findings:    []domain.Finding{},
	}
	if progress == nil || len(progress.CompletedChapters) == 0 {
		report.Notes = append(report.Notes, "尚无已完成章节")
		return report, nil
	}
	chapters := append([]int(nil), progress.CompletedChapters...)
	sort.Ints(chapters)
	inputs, missing, err := loadInputs(st, chapters)
	if err != nil {
		return nil, err
	}
	report.Chapters = len(chapters)
	for _, ch := range missing {
		report.Findings = append(report.Findings, domain.Finding{
			Rule:       "chapter_file_missing",
			Severity:   domain.SeverityCritical,
			Chapters:   []int{ch},
			Evidence:   fmt.Sprintf("chapters/%02d.md 为空或不存在", ch),
			Message:    "progress 标记该章已完成，但工作区正文缺失",
			RepairKind: domain.RepairFactFix,
		})
	}

	contract, err := st.Contract.Load()
	if err != nil {
		return nil, fmt.Errorf("bookcheck: load contract: %w", err)
	}
	if contract != nil {
		outlineTotal := outlineChapterCount(st)
		if err := contract.Validate(outlineTotal); err != nil {
			report.Findings = append(report.Findings, domain.Finding{
				Rule:       "contract_invalid",
				Severity:   domain.SeverityError,
				Message:    "书级契约无效：" + err.Error(),
				RepairKind: domain.RepairOutlineChange,
			})
			contract = nil
		}
	}
	report.Contract = contract != nil
	if contract == nil {
		report.Notes = append(report.Notes, "contract missing：仅执行文本级检查，跳过结构/契约覆盖检查")
	}

	base := checkInputs(inputs, contract, cfg, 0)
	report.Findings = append(report.Findings, base.Findings...)
	report.Stats = base.Stats
	report.Stats.Chapters = len(inputs)

	// 手改漂移：ChapterRecord 与 chapters/*.md 不一致。旧书可能没有记录，
	// 只有记录存在时才比较；缺失记录由 revision.Scan 负责报错。
	for _, in := range inputs {
		record, err := st.ChapterRecords.Load(in.Chapter)
		if err != nil {
			if errors.Is(err, store.ErrChapterRecordDigestMismatch) {
				report.Findings = append(report.Findings, domain.Finding{
					Rule:       "chapter_record_drift",
					Severity:   domain.SeverityCritical,
					Chapters:   []int{in.Chapter},
					Evidence:   err.Error(),
					Message:    "第 " + itoa(in.Chapter) + " 章接纳记录摘要与内容不一致或正文已被外部修改，事实层需要重新接纳；请先执行 /sync",
					RepairKind: domain.RepairFactFix,
				})
				continue
			}
			report.Findings = append(report.Findings, domain.Finding{
				Rule:       "chapter_record_invalid",
				Severity:   domain.SeverityCritical,
				Chapters:   []int{in.Chapter},
				Evidence:   err.Error(),
				Message:    "第 " + itoa(in.Chapter) + " 章接纳记录损坏，无法校验手改漂移；请先修复记录或执行 /sync 重建接纳记录",
				RepairKind: domain.RepairFactFix,
			})
			continue
		}
		if record == nil {
			continue
		}
		current := domain.ChapterContentSHA256(in.Content)
		if record.ContentSHA256 != current {
			report.Findings = append(report.Findings, domain.Finding{
				Rule:       "chapter_record_drift",
				Severity:   domain.SeverityCritical,
				Chapters:   []int{in.Chapter},
				Evidence:   fmt.Sprintf("record=%s current=%s", shortSHA(record.ContentSHA256), shortSHA(current)),
				Message:    "第 " + itoa(in.Chapter) + " 章正文已被外部修改，ChapterRecord/事实层仍是旧版本；请先执行 /sync 接纳修订",
				RepairKind: domain.RepairFactFix,
			})
		}
	}
	return report, nil
}

// CheckChapter 对单章做增量检查：本章文本卫生 + 本章与已完成章节的重复 + 本章契约声明范围。
// chapter 可以尚未完成（commit 前置校验），因此 other 章来自 Progress.CompletedChapters。
func CheckChapter(st *store.Store, chapter int, content string, cfg Config) (*domain.BookCheckReport, error) {
	cfg = cfg.Normalize()
	// 单章提交只做当场可改的卫生与契约声明检查；跨章重复留到完结门禁统一处理。
	cfg.SkipCrossChapterDuplicates = true
	progress, err := st.Progress.Load()
	if err != nil {
		return nil, fmt.Errorf("bookcheck: load progress: %w", err)
	}
	report := &domain.BookCheckReport{
		GeneratedAt: time.Now().Format(time.RFC3339),
		Findings:    []domain.Finding{},
	}
	inputs := []ChapterInput{{Chapter: chapter, Content: content}}
	if progress != nil {
		var others []int
		for _, ch := range progress.CompletedChapters {
			if ch != chapter {
				others = append(others, ch)
			}
		}
		sort.Ints(others)
		otherInputs, _, err := loadInputs(st, others)
		if err != nil {
			return nil, err
		}
		inputs = append(inputs, otherInputs...)
		sort.Slice(inputs, func(i, j int) bool { return inputs[i].Chapter < inputs[j].Chapter })
	}
	contract, err := st.Contract.Load()
	if err != nil {
		return nil, fmt.Errorf("bookcheck: load contract: %w", err)
	}
	if contract != nil {
		if err := contract.Validate(outlineChapterCount(st)); err != nil {
			report.Findings = append(report.Findings, domain.Finding{
				Rule:       "contract_invalid",
				Severity:   domain.SeverityError,
				Message:    "书级契约无效：" + err.Error(),
				RepairKind: domain.RepairOutlineChange,
			})
			contract = nil
		}
	}
	report.Contract = contract != nil
	report.Chapters = 1
	base := checkInputs(inputs, contract, cfg, chapter)
	report.Findings = append(report.Findings, base.Findings...)
	report.Stats = base.Stats
	report.Stats.Chapters = len(inputs)
	return report, nil
}

func loadInputs(st *store.Store, chapters []int) ([]ChapterInput, []int, error) {
	inputs := make([]ChapterInput, 0, len(chapters))
	var missing []int
	for _, ch := range chapters {
		text, err := st.Drafts.LoadChapterText(ch)
		if err != nil {
			return nil, nil, fmt.Errorf("bookcheck: load chapter %d: %w", ch, err)
		}
		if text == "" {
			missing = append(missing, ch)
			continue
		}
		inputs = append(inputs, ChapterInput{Chapter: ch, Title: chapterTitle(text), Content: text})
	}
	return inputs, missing, nil
}

func outlineChapterCount(st *store.Store) int {
	volumes, err := st.Outline.LoadLayeredOutline()
	if err == nil && len(volumes) > 0 {
		return len(domain.FlattenOutline(volumes))
	}
	outline, err := st.Outline.LoadOutline()
	if err != nil {
		return 0
	}
	return len(outline)
}

func shortSHA(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

type checkOutput struct {
	Findings []domain.Finding
	Stats    domain.BookCheckStats
}

// checkInputs 是核心确定性规则集合。onlyChapter>0 时只报告涉及该章的问题。
func checkInputs(inputs []ChapterInput, contract *domain.BookContract, cfg Config, onlyChapter int) checkOutput {
	var out checkOutput
	byChapter := make(map[int]ChapterInput, len(inputs))
	for _, in := range inputs {
		byChapter[in.Chapter] = in
		if onlyChapter == 0 || onlyChapter == in.Chapter {
			out.Stats.Paragraphs += len(bodyLines(in.Content))
			out.Stats.Sentences += len(splitSentences(in.Content))
		}
	}

	// 1. 文本卫生（只检查目标章）
	for _, in := range inputs {
		if onlyChapter > 0 && in.Chapter != onlyChapter {
			continue
		}
		out.Stats.ASCIIQuotes += strings.Count(in.Content, "\"") + strings.Count(in.Content, "'")
		if strings.Count(in.Content, "“") != strings.Count(in.Content, "”") || strings.Count(in.Content, "‘") != strings.Count(in.Content, "’") {
			out.Stats.UnbalancedQuote++
		}
		out.Findings = append(out.Findings, checkHygiene(in, contract)...)
	}

	// 2. 重复：只保留涉及 onlyChapter 的组。commit 期单章增量检查跳过跨章重复，
	//    统一留到完结/验收阶段扫描，避免未写完就返工、以及一对重复章被双方同时入队。
	if onlyChapter == 0 || !cfg.SkipCrossChapterDuplicates {
		exact, exactCount := findExactParagraphDuplicates(inputs, contract, cfg)
		near := findNearDuplicateParagraphs(inputs, contract, cfg)
		sent, sentCount := findDuplicateSentences(inputs, contract, cfg)
		for _, f := range exact {
			if onlyChapter == 0 || containsInt(f.Chapters, onlyChapter) {
				out.Findings = append(out.Findings, f)
				if f.Blocking() {
					out.Stats.DuplicateBlocks++
				}
			}
		}
		for _, f := range near {
			if onlyChapter == 0 || containsInt(f.Chapters, onlyChapter) {
				out.Findings = append(out.Findings, f)
			}
		}
		for _, f := range sent {
			if onlyChapter == 0 || containsInt(f.Chapters, onlyChapter) {
				out.Findings = append(out.Findings, f)
				if f.Blocking() {
					out.Stats.DuplicateSents++
				}
			}
		}
		if onlyChapter == 0 {
			out.Stats.DuplicateBlocks = exactCount + countBlocking(near)
			out.Stats.DuplicateSents = sentCount
		}
	}

	// 3. 契约检查
	if contract != nil {
		out.Findings = append(out.Findings, checkContract(inputs, byChapter, contract, cfg, onlyChapter)...)
		if onlyChapter == 0 {
			out.Findings = append(out.Findings, checkHardFacts(inputs, contract)...)
			out.Findings = append(out.Findings, checkDramaturgy(contract, byChapter)...)
		}
	}

	// 4. 风格统计（仅全量检查；样本不足时 Compute 返回 nil）
	if onlyChapter == 0 {
		out.Findings = append(out.Findings, checkStyle(inputs)...)
	}
	return out
}

func containsInt(xs []int, target int) bool {
	for _, x := range xs {
		if x == target {
			return true
		}
	}
	return false
}

func countBlocking(findings []domain.Finding) int {
	n := 0
	for _, f := range findings {
		if f.Blocking() {
			n++
		}
	}
	return n
}

func checkHygiene(in ChapterInput, contract *domain.BookContract) []domain.Finding {
	var findings []domain.Finding
	content := in.Content
	ascii := strings.Count(content, "\"") + strings.Count(content, "'")
	if ascii > 0 {
		findings = append(findings, domain.Finding{
			Rule:       "ascii_quote",
			Severity:   domain.SeverityCritical,
			Chapters:   []int{in.Chapter},
			Evidence:   fmt.Sprintf("ASCII 引号 %d 处（\"=%d, '=%d）", ascii, strings.Count(content, "\""), strings.Count(content, "'")),
			Message:    "正文出现 ASCII 引号，本书统一使用中文弯引号 “”",
			RepairKind: domain.RepairEdit,
		})
	}
	openCurly, closeCurly := strings.Count(content, "“"), strings.Count(content, "”")
	openSingle, closeSingle := strings.Count(content, "‘"), strings.Count(content, "’")
	if openCurly != closeCurly || openSingle != closeSingle {
		findings = append(findings, domain.Finding{
			Rule:       "unbalanced_quotes",
			Severity:   domain.SeverityCritical,
			Chapters:   []int{in.Chapter},
			Evidence:   fmt.Sprintf("“=%d ”=%d ‘=%d ’=%d", openCurly, closeCurly, openSingle, closeSingle),
			Message:    "中文弯引号不配对",
			RepairKind: domain.RepairEdit,
		})
	}
	corner := strings.Count(content, "「") + strings.Count(content, "」") + strings.Count(content, "『") + strings.Count(content, "』")
	if corner > 0 {
		findings = append(findings, domain.Finding{
			Rule:       "corner_quotes",
			Severity:   domain.SeverityCritical,
			Chapters:   []int{in.Chapter},
			Evidence:   fmt.Sprintf("「」『』 共 %d 处", corner),
			Message:    "正文出现直角引号，本书统一使用中文弯引号 “”",
			RepairKind: domain.RepairEdit,
		})
	}
	if contract != nil {
		for _, entry := range contract.Forbidden {
			entry = strings.TrimSpace(entry)
			name := ""
			if strings.HasPrefix(entry, "name:") {
				name = strings.TrimSpace(strings.TrimPrefix(entry, "name:"))
			}
			if name == "" {
				continue
			}
			if n := strings.Count(content, name); n > 0 {
				findings = append(findings, domain.Finding{
					Rule:       "forbidden_name",
					Severity:   domain.SeverityCritical,
					Chapters:   []int{in.Chapter},
					Evidence:   fmt.Sprintf("%q 出现 %d 次", name, n),
					Message:    "正文出现契约禁用的旧名/禁用名：" + name,
					RepairKind: domain.RepairRewrite,
				})
			}
		}
	}
	var allowedLatin []string
	if contract != nil {
		allowedLatin = contract.AllowedLatinTerms
	}
	for _, v := range rules.LintWithAllowedTerms(content, allowedLatin) {
		sev := domain.SeverityWarning
		rule := "text_lint_" + v.Rule
		if v.Rule == "markdown_residue" {
			sev = domain.SeverityError
		}
		findings = append(findings, domain.Finding{
			Rule:       rule,
			Severity:   sev,
			Chapters:   []int{in.Chapter},
			Evidence:   fmt.Sprintf("%s（%v 次）", v.Target, v.Actual),
			Message:    "文本规则命中：" + v.Rule,
			RepairKind: domain.RepairEdit,
		})
	}
	return findings
}

func checkContract(inputs []ChapterInput, byChapter map[int]ChapterInput, contract *domain.BookContract, cfg Config, onlyChapter int) []domain.Finding {
	var findings []domain.Finding
	completed := make(map[int]ChapterInput, len(inputs))
	for _, in := range inputs {
		completed[in.Chapter] = in
	}

	// 章数与单章字数只在全量检查时判定。
	if onlyChapter == 0 {
		if contract.TotalChapters > 0 && len(inputs) != contract.TotalChapters {
			findings = append(findings, domain.Finding{
				Rule:       "chapter_count",
				Severity:   domain.SeverityError,
				Message:    fmt.Sprintf("已完成章数 %d 与契约 total_chapters=%d 不一致", len(inputs), contract.TotalChapters),
				RepairKind: domain.RepairOutlineChange,
			})
		}
		minWords, maxWords := contract.WordRange[0], contract.WordRange[1]
		if minWords > 0 || maxWords > 0 {
			for _, in := range inputs {
				words := CountWords(in.Content)
				if (minWords > 0 && words < minWords) || (maxWords > 0 && words > maxWords) {
					findings = append(findings, domain.Finding{
						Rule:       "chapter_word_count",
						Severity:   domain.SeverityError,
						Chapters:   []int{in.Chapter},
						Evidence:   fmt.Sprintf("当前 %d 字，契约范围 [%d,%d]", words, minWords, maxWords),
						Message:    "章节字数超出契约范围",
						RepairKind: domain.RepairRewrite,
					})
				}
			}
		}
	}

	// Beats：owner 章必须已完成；keywords 全部出现在 owner 章正文。
	for _, beat := range contract.Beats {
		if onlyChapter > 0 && beat.OwnerChapter != onlyChapter {
			continue
		}
		in, ok := completed[beat.OwnerChapter]
		if !ok {
			if onlyChapter == 0 {
				findings = append(findings, domain.Finding{
					Rule:       "beat_not_owned",
					Severity:   domain.SeverityError,
					Chapters:   []int{beat.OwnerChapter},
					Evidence:   beat.ID + ": " + beat.Text,
					Message:    "关键情节点 owner 章节尚未完成",
					RepairKind: domain.RepairOutlineChange,
				})
			}
			continue
		}
		for _, kw := range beat.Keywords {
			kw = strings.TrimSpace(kw)
			if kw == "" {
				continue
			}
			if !strings.Contains(in.Content, kw) {
				findings = append(findings, domain.Finding{
					Rule:       "beat_missing_keyword",
					Severity:   domain.SeverityError,
					Chapters:   []int{beat.OwnerChapter},
					Evidence:   fmt.Sprintf("%s 缺少关键词 %q", beat.ID, kw),
					Message:    "关键情节点未在 owner 章兑现：" + beat.Text,
					RepairKind: domain.RepairRewrite,
				})
			}
		}
	}

	// Endings：keywords 必须出现在指定章（缺省最后两章）；仅全量检查时判定，
	// 因为结局元素可能分布在最后两章，单章提交时无法知道另一章是否补上。
	if onlyChapter == 0 && len(contract.Endings) > 0 {
		targetChapters := func(ending domain.ContractEnding) []int {
			if len(ending.Chapters) > 0 {
				return ending.Chapters
			}
			last := contract.TotalChapters
			if last == 0 {
				for ch := range completed {
					if ch > last {
						last = ch
					}
				}
			}
			var out []int
			if last-1 > 0 {
				out = append(out, last-1)
			}
			if last > 0 {
				out = append(out, last)
			}
			return out
		}
		for _, ending := range contract.Endings {
			chs := targetChapters(ending)
			combined := strings.Builder{}
			for _, ch := range chs {
				if in, ok := completed[ch]; ok {
					combined.WriteString(in.Content)
					combined.WriteString("\n")
				}
			}
			text := combined.String()
			for _, kw := range ending.Keywords {
				kw = strings.TrimSpace(kw)
				if kw == "" {
					continue
				}
				if !strings.Contains(text, kw) {
					findings = append(findings, domain.Finding{
						Rule:       "ending_missing",
						Severity:   domain.SeverityError,
						Chapters:   chs,
						Evidence:   fmt.Sprintf("%s 缺少结局关键词 %q", ending.ID, kw),
						Message:    "结局必备元素未在目标章出现：" + ending.Text,
						RepairKind: domain.RepairRewrite,
					})
				}
			}
		}
	}

	// Scenes：owner 章必须已完成；只有 cold_open/reference 场景的章节有字数上限。
	scenesByOwner := contract.ScenesByOwner()
	owners := make([]int, 0, len(scenesByOwner))
	for owner := range scenesByOwner {
		owners = append(owners, owner)
	}
	sort.Ints(owners)
	for _, owner := range owners {
		scenes := scenesByOwner[owner]
		if onlyChapter > 0 && owner != onlyChapter {
			continue
		}
		in, ok := completed[owner]
		if !ok {
			if onlyChapter == 0 {
				findings = append(findings, domain.Finding{
					Rule:       "scene_not_owned",
					Severity:   domain.SeverityError,
					Chapters:   []int{owner},
					Message:    "场景 owner 章节尚未完成",
					RepairKind: domain.RepairOutlineChange,
				})
			}
			continue
		}
		hasFull := false
		for _, scene := range scenes {
			if scene.EffectiveMode() == domain.SceneModeFull {
				hasFull = true
				break
			}
		}
		if !hasFull && (onlyChapter == 0 || !cfg.SkipCrossChapterDuplicates) {
			words := CountWords(in.Content)
			if words > cfg.MaxNonFullWords {
				findings = append(findings, domain.Finding{
					Rule:       "cold_open_over_budget",
					Severity:   domain.SeverityCritical,
					Chapters:   []int{owner},
					Evidence:   fmt.Sprintf("章字数 %d，非 full 场景上限 %d", words, cfg.MaxNonFullWords),
					Message:    "本章只拥有 cold_open/reference 场景，却写成完整场；应压缩，正本归 full owner 章",
					RepairKind: domain.RepairCompress,
				})
			}
		}
	}
	return findings
}

func checkStyle(inputs []ChapterInput) []domain.Finding {
	chapters := make([]string, 0, len(inputs))
	titles := make([]string, 0, len(inputs))
	for _, in := range inputs {
		chapters = append(chapters, in.Content)
		titles = append(titles, in.Title)
	}
	stats := stylestat.Compute(stylestat.Input{Chapters: chapters, Titles: titles})
	if stats == nil {
		return nil
	}
	var findings []domain.Finding
	// 原始 Markdown 标题行的“第N章”前缀差异会在导出时被 canonical title 统一，
	// 不再作为 BookCheck 噪音告警；这里只保留真正影响成品的统计信号。
	if stats.Ending.ShortRatio >= 0.9 {
		findings = append(findings, domain.Finding{
			Rule:     "ending_shape_uniform",
			Severity: domain.SeverityWarning,
			Evidence: fmt.Sprintf("短结尾占比 %.2f，章末行长中位数 %d", stats.Ending.ShortRatio, stats.Ending.MedianRunes),
			Message:  "章末形态高度同构（几乎全是短句收尾）",
		})
	}
	if stats.OpeningTimeRate >= 0.8 {
		findings = append(findings, domain.Finding{
			Rule:     "opening_time_uniform",
			Severity: domain.SeverityWarning,
			Evidence: fmt.Sprintf("开篇时间词起手率 %.2f", stats.OpeningTimeRate),
			Message:  "章首高度同构（几乎每章都以时间/醒来式起手），建议轮换开场方式",
		})
	}
	if stats.LongSentenceRatio >= 0.25 {
		findings = append(findings, domain.Finding{
			Rule:     "long_sentence_ratio",
			Severity: domain.SeverityWarning,
			Evidence: fmt.Sprintf("超过50字长句占比 %.2f", stats.LongSentenceRatio),
			Message:  "长句占比偏高（单句超过50字），建议按动作/视线/情绪变化断句，同时保留长短句对比",
		})
	}
	return findings
}

// SaveReport 把报告落盘为 meta/bookcheck.json 与 meta/bookcheck.md。
func SaveReport(st *store.Store, report *domain.BookCheckReport) error {
	if report == nil {
		return nil
	}
	return st.BookCheck.Save(*report, Markdown(report))
}

// Summary 是返回给 commit_chapter / TUI 的精简摘要。
type Summary struct {
	Blocking int                   `json:"blocking"`
	Findings []domain.Finding      `json:"findings,omitempty"`
	Stats    domain.BookCheckStats `json:"stats,omitempty"`
	Contract bool                  `json:"contract"`
}

// Summarize 生成精简摘要；最多保留 max 条 finding。
func Summarize(report *domain.BookCheckReport, max int) *Summary {
	if report == nil {
		return nil
	}
	s := &Summary{Contract: report.Contract, Stats: report.Stats}
	for _, f := range report.Findings {
		if f.Blocking() {
			s.Blocking++
		}
		if max <= 0 || len(s.Findings) < max {
			s.Findings = append(s.Findings, f)
		}
	}
	return s
}
