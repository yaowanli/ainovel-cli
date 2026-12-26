// Package compliance 提供投稿前平台合规自检。
//
// 它不做平台审核的最终裁定，而是把常见的毙稿风险提前、确定性地暴露给作者：
// 敏感/红线词、色情擦边、血腥暴力、自残自杀、违法违禁、广告联系方式、元信息缺失、
// 未完结/字数不足，以及 BookCheck 阻塞项。结果是可修改的清单，不自动改正文。
package compliance

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/voocel/ainovel-cli/internal/bookcheck"
	"github.com/voocel/ainovel-cli/internal/domain"
	"github.com/voocel/ainovel-cli/internal/store"
)

const (
	reportJSONPath = "meta/compliance.json"
	reportMDPath   = "meta/compliance.md"
	failuresPath   = "meta/submission_failures.json"
	// MinWords 是通用投稿字数预警线；平台各自要求不同，低于它只作 warning。
	MinWords = 20000
	// MinShortWords 是短故事/短篇题材的字数预警线（番茄短故事作家课堂建议 3000 字以上）。
	MinShortWords = 3000
	// IntroRecommendedRunes / IntroMaxRunes 是短故事导语的建议长度与预警上限（约 300 字）。
	IntroRecommendedRunes = 300
	IntroMaxRunes         = 600
)

type Severity string

const (
	SeverityInfo    Severity = "info"
	SeverityWarning Severity = "warning"
	SeverityError   Severity = "error"
)

func (s Severity) blocks() bool { return s == SeverityError }

type Finding struct {
	Category   string   `json:"category"`
	Rule       string   `json:"rule"`
	Severity   Severity `json:"severity"`
	Chapters   []int    `json:"chapters,omitempty"`
	Evidence   string   `json:"evidence,omitempty"`
	Message    string   `json:"message"`
	Suggestion string   `json:"suggestion,omitempty"`
}

type Report struct {
	GeneratedAt string                `json:"generated_at"`
	Platform    string                `json:"platform,omitempty"`
	Verdict     string                `json:"verdict"` // pass / warning / block
	Summary     Summary               `json:"summary"`
	Findings    []Finding             `json:"findings"`
	Comparison  *Comparison           `json:"comparison,omitempty"`
	Notes       []string              `json:"notes,omitempty"`
	Stats       domain.BookCheckStats `json:"stats,omitempty"`
}

// Comparison 是本次自检/复检相对上一份报告的差异，帮助作者在平台不提供
// 驳回原因的情况下自行排查：哪些风险是新增的、哪些已经消除、哪些仍然存在。
type Comparison struct {
	PreviousVerdict string    `json:"previous_verdict,omitempty"`
	New             []Finding `json:"new,omitempty"`
	Resolved        []Finding `json:"resolved,omitempty"`
	Unchanged       int       `json:"unchanged"`
	Remaining       int       `json:"remaining"`
	FirstReport     bool      `json:"first_report,omitempty"`
}

func findingKey(f Finding) string {
	chs := make([]string, len(f.Chapters))
	for i, ch := range f.Chapters {
		chs[i] = fmt.Sprintf("%d", ch)
	}
	sort.Strings(chs)
	return f.Rule + "|" + strings.Join(chs, ",")
}

// Compare 返回 cur 相对 prev 的差异；prev 为 nil 时标记为首次报告。
func Compare(prev, cur *Report) *Comparison {
	if cur == nil {
		return nil
	}
	if prev == nil {
		return &Comparison{FirstReport: true, Remaining: len(cur.Findings)}
	}
	cmp := &Comparison{PreviousVerdict: prev.Verdict}
	prevMap := make(map[string]Finding, len(prev.Findings))
	for _, f := range prev.Findings {
		prevMap[findingKey(f)] = f
	}
	curMap := make(map[string]Finding, len(cur.Findings))
	for _, f := range cur.Findings {
		key := findingKey(f)
		curMap[key] = f
		if _, ok := prevMap[key]; ok {
			cmp.Unchanged++
		} else {
			cmp.New = append(cmp.New, f)
		}
	}
	for key, f := range prevMap {
		if _, ok := curMap[key]; !ok {
			cmp.Resolved = append(cmp.Resolved, f)
		}
	}
	cmp.Remaining = cmp.Unchanged + len(cmp.New)
	sort.SliceStable(cmp.New, func(i, j int) bool { return cmp.New[i].Rule < cmp.New[j].Rule })
	sort.SliceStable(cmp.Resolved, func(i, j int) bool { return cmp.Resolved[i].Rule < cmp.Resolved[j].Rule })
	return cmp
}

type Summary struct {
	Errors   int `json:"errors"`
	Warnings int `json:"warnings"`
	Infos    int `json:"infos"`
}

// SubmissionFailure 是一次投稿失败记录。平台通常不告知驳回原因，
// Reason 是作者自己的猜测/备注（可空），用于后续复检时回忆排查方向。
type SubmissionFailure struct {
	Time     string `json:"time"`
	Platform string `json:"platform,omitempty"`
	Note     string `json:"note,omitempty"`
}

type ruleTerm struct {
	term       string
	severity   Severity
	suggestion string
}

type ruleGroup struct {
	category string
	rule     string
	terms    []ruleTerm
}

// builtinGroups 是通用平台的高频毙稿风险词库。刻意只收明显高风险表达，
// 避免把正常叙事词（如“杀”“血”）误判成违规；具体平台规则可在后续扩展。
var builtinGroups = []ruleGroup{
	{
		category: "political", rule: "political_sensitive",
		terms: []ruleTerm{
			{"颠覆国家", SeverityError, "涉及现实政治敏感表述，建议删除或改为架空虚构设定"},
			{"分裂国家", SeverityError, "涉及现实政治敏感表述，建议删除或改为架空虚构设定"},
			{"台独", SeverityError, "涉及现实政治敏感表述，建议删除或改为架空虚构设定"},
			{"藏独", SeverityError, "涉及现实政治敏感表述，建议删除或改为架空虚构设定"},
			{"疆独", SeverityError, "涉及现实政治敏感表述，建议删除或改为架空虚构设定"},
			{"港独", SeverityError, "涉及现实政治敏感表述，建议删除或改为架空虚构设定"},
			{"法轮功", SeverityError, "涉及高危敏感词，建议彻底移除"},
		},
	},
	{
		category: "sexual", rule: "sexual_explicit",
		terms: []ruleTerm{
			{"性交", SeverityError, "明确色情描写会被审核拦截，建议删改或改为淡出处理"},
			{"做爱", SeverityError, "明确色情描写会被审核拦截，建议删改或改为淡出处理"},
			{"强奸", SeverityError, "性侵/色情暴力内容风险高，建议弱化或改为结果性叙述"},
			{"轮奸", SeverityError, "性侵/色情暴力内容风险高，建议删除"},
			{"乱伦", SeverityError, "伦理禁区内容风险高，建议删除或改写"},
			{"奸淫", SeverityError, "色情/性暴力词汇风险高，建议删改"},
			{"乳头", SeverityError, "露骨身体描写风险高，建议删改"},
			{"阴茎", SeverityError, "露骨身体描写风险高，建议删改"},
			{"阴道", SeverityError, "露骨身体描写风险高，建议删改"},
			{"卖淫", SeverityError, "色情交易内容易被毙，建议删改"},
			{"嫖娼", SeverityError, "色情交易内容易被毙，建议删改"},
		},
	},
	{
		category: "self_harm", rule: "suicide_self_harm",
		terms: []ruleTerm{
			{"自杀", SeverityError, "自杀/自残描写是平台高风险项，建议弱化或改为非具体方式的情绪描写"},
			{"自残", SeverityError, "自杀/自残描写是平台高风险项，建议弱化"},
			{"割腕", SeverityError, "具体自残方式风险高，建议删除具体手法"},
			{"上吊", SeverityError, "具体自杀方式风险高，建议删除具体手法"},
			{"跳楼", SeverityError, "具体自杀方式风险高，建议删除具体手法"},
			{"跳河", SeverityError, "具体自杀方式风险高，建议改为意外落水或删改"},
			{"投河", SeverityError, "具体自杀方式风险高，建议改为意外落水或删改"},
			{"服毒", SeverityError, "具体自杀方式风险高，建议删除具体手法"},
		},
	},
	{
		category: "violence", rule: "gore_violence",
		terms: []ruleTerm{
			{"分尸", SeverityError, "极端血腥/肢解描写易被毙，建议删改"},
			{"碎尸", SeverityError, "极端血腥/肢解描写易被毙，建议删改"},
			{"开膛", SeverityError, "极端血腥描写风险高，建议弱化"},
			{"剥皮", SeverityError, "虐待/血腥描写风险高，建议弱化"},
			{"虐杀", SeverityError, "虐待/血腥描写风险高，建议弱化"},
			{"爆头", SeverityError, "极端暴力细节风险高，建议弱化"},
			{"血泊", SeverityWarning, "血腥场面可能触发审核，建议控制细节"},
		},
	},
	{
		category: "minor", rule: "minor_protection",
		terms: []ruleTerm{
			{"幼女", SeverityError, "涉未成年人性化内容高危，建议删除"},
			{"猥亵儿童", SeverityError, "涉未成年人性侵内容高危，建议删除"},
			{"童婚", SeverityError, "涉未成年人伦理高危，建议删除或架空淡化"},
		},
	},
	{
		category: "illegal", rule: "illegal_goods",
		terms: []ruleTerm{
			{"制毒", SeverityError, "制毒/毒品教程类内容高危，建议删除"},
			{"贩毒", SeverityError, "毒品交易内容高危，建议删除或改为反毒主题"},
			{"冰毒", SeverityError, "毒品名称与细节风险高，建议删改"},
			{"海洛因", SeverityError, "毒品名称与细节风险高，建议删改"},
			{"赌博网站", SeverityError, "赌博引流内容高危，建议删除"},
			{"洗钱教程", SeverityError, "违法教程内容高危，建议删除"},
		},
	},
}

var adPatterns = []struct {
	re         *regexp.Regexp
	rule       string
	message    string
	suggestion string
}{
	{regexp.MustCompile(`(?i)(?:https?://|www\.)[^\s，。！？"”’]+`), "external_url", "正文/简介出现外部网址", "删除外链，避免被判定为站外引流"},
	{regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}`), "email_address", "出现邮箱地址", "删除联系方式"},
	{regexp.MustCompile(`(?:微信|vx|wx|qq|Q群|QQ群)\s*[:：]?\s*[A-Za-z0-9_-]{5,}`), "contact_info", "出现社交联系方式", "删除联系方式与引流信息"},
	{regexp.MustCompile(`1[3-9]\d{9}`), "phone_number", "出现手机号", "删除手机号等个人信息"},
}

// Check 执行投稿前合规自检。纯确定性检查，不调用 LLM、不改正文。
func Check(st *store.Store, platform string) (*Report, error) {
	if st == nil {
		return nil, fmt.Errorf("compliance: store is nil")
	}
	report := &Report{
		GeneratedAt: time.Now().Format(time.RFC3339),
		Platform:    strings.TrimSpace(platform),
		Verdict:     "pass",
		Findings:    []Finding{},
	}

	book, err := st.Book.Load()
	if err != nil {
		return nil, fmt.Errorf("compliance: load book: %w", err)
	}
	runMeta, _ := st.RunMeta.Load()
	isShort := runMeta != nil && runMeta.PlanningTier == domain.PlanningTierShort
	if book == nil {
		report.Findings = append(report.Findings, Finding{
			Category: "metadata", Rule: "book_missing", Severity: SeverityError,
			Message: "缺少作品元信息（meta/book.json）", Suggestion: "先保存正式书名与简介",
		})
	} else {
		report.Findings = append(report.Findings, scanText(book.Title, "metadata", "title", 0)...)
		report.Findings = append(report.Findings, scanText(book.Synopsis, "metadata", "synopsis", 0)...)
		if strings.TrimSpace(book.Title) == "" {
			report.Findings = append(report.Findings, Finding{
				Category: "metadata", Rule: "title_missing", Severity: SeverityError,
				Message: "书名为空", Suggestion: "填写正式书名后再投稿",
			})
		}
		synLen := len([]rune(strings.TrimSpace(book.Synopsis)))
		if synLen == 0 {
			report.Findings = append(report.Findings, Finding{
				Category: "metadata", Rule: "synopsis_missing", Severity: SeverityWarning,
				Message: "简介为空", Suggestion: "补充面向读者的简介，避免审核退回",
			})
		} else if synLen < 50 {
			report.Findings = append(report.Findings, Finding{
				Category: "metadata", Rule: "synopsis_short", Severity: SeverityWarning,
				Message: fmt.Sprintf("简介偏短（%d 字）", synLen), Suggestion: "补充主线冲突与卖点，建议 100 字以上",
			})
		}
		intro := strings.TrimSpace(book.Intro)
		if intro != "" {
			report.Findings = append(report.Findings, scanText(intro, "metadata", "intro", 0)...)
			introLen := len([]rune(intro))
			if introLen < 50 {
				report.Findings = append(report.Findings, Finding{
					Category: "metadata", Rule: "intro_short", Severity: SeverityWarning,
					Message:    fmt.Sprintf("导语偏短（%d 字）", introLen),
					Suggestion: fmt.Sprintf("短故事导语建议约 %d 字：前三行切入核心冲突/反常/悬念，用具体场景与动作呈现", IntroRecommendedRunes),
				})
			} else if introLen > IntroMaxRunes {
				report.Findings = append(report.Findings, Finding{
					Category: "metadata", Rule: "intro_long", Severity: SeverityWarning,
					Message:    fmt.Sprintf("导语偏长（%d 字）", introLen),
					Suggestion: fmt.Sprintf("建议压缩到约 %d 字，保留一个核心钩子与最具体的场面，减少背景铺垫", IntroRecommendedRunes),
				})
			}
		} else if isShort {
			report.Findings = append(report.Findings, Finding{
				Category: "metadata", Rule: "intro_missing", Severity: SeverityWarning,
				Message:    "短篇/短故事缺少导语（intro）",
				Suggestion: "通过 save_book 或手动在 meta/book.json 补充 intro：约 300 字，前三行切入核心冲突/悬念/反差/关键证据，并与正文承诺一致",
			})
		}
	}

	progress, err := st.Progress.Load()
	if err != nil {
		return nil, fmt.Errorf("compliance: load progress: %w", err)
	}
	if progress == nil || len(progress.CompletedChapters) == 0 {
		report.Findings = append(report.Findings, Finding{
			Category: "structure", Rule: "no_completed_chapters", Severity: SeverityError,
			Message: "尚无已完成章节，无法投稿", Suggestion: "先完成正文",
		})
	} else {
		report.Stats.Chapters = len(progress.CompletedChapters)
		report.Stats.Paragraphs = 0
		chs := append([]int(nil), progress.CompletedChapters...)
		sort.Ints(chs)
		totalWords := 0
		for _, ch := range chs {
			text, err := st.Drafts.LoadChapterText(ch)
			if err != nil {
				return nil, fmt.Errorf("compliance: load chapter %d: %w", ch, err)
			}
			if strings.TrimSpace(text) == "" {
				report.Findings = append(report.Findings, Finding{
					Category: "structure", Rule: "chapter_file_missing", Severity: SeverityError,
					Chapters: []int{ch}, Message: fmt.Sprintf("第 %d 章正文文件为空或缺失", ch),
					Suggestion: "修复章节文件后再投稿",
				})
				continue
			}
			totalWords += countWords(text)
			report.Stats.ASCIIQuotes += strings.Count(text, `"`) + strings.Count(text, `'`)
			if strings.Count(text, "“") != strings.Count(text, "”") || strings.Count(text, "‘") != strings.Count(text, "’") {
				report.Stats.UnbalancedQuote++
			}
			report.Findings = append(report.Findings, scanText(text, "content", "chapter", ch)...)
		}
		if progress.Phase != domain.PhaseComplete {
			report.Findings = append(report.Findings, Finding{
				Category: "structure", Rule: "book_not_complete", Severity: SeverityWarning,
				Message:    fmt.Sprintf("作品尚未完结（当前阶段：%s）", progress.Phase),
				Suggestion: "确认平台是否接受连载投稿；完本投稿请先写完并完结",
			})
		}
		minWords := MinWords
		if isShort {
			minWords = MinShortWords
		}
		if totalWords < minWords {
			sev := SeverityWarning
			if totalWords == 0 {
				sev = SeverityError
			}
			label := "通用投稿预警线"
			hint := "多数平台要求至少 2 万字以上（不同平台标准不同，按目标平台确认）"
			if isShort {
				label = "短故事预警线"
				hint = "短故事通常建议至少 3000 字以上（按目标平台确认）；篇幅不足优先补关键情节过程，而非重复描写"
			}
			report.Findings = append(report.Findings, Finding{
				Category: "structure", Rule: "word_count_low", Severity: sev,
				Message:    fmt.Sprintf("全书字数约 %d，低于%s %d", totalWords, label, minWords),
				Suggestion: hint,
			})
		}
	}

	// 复用 BookCheck 的确定性门禁：投稿前也必须没有阻塞项。
	bc, err := bookcheck.CheckBook(st, bookcheck.DefaultConfig())
	if err == nil && bc != nil {
		report.Stats = bc.Stats
		if report.Stats.Chapters == 0 {
			report.Stats.Chapters = len(completedChapters(progress))
		}
		for _, f := range bc.BlockingFindings() {
			report.Findings = append(report.Findings, Finding{
				Category: "bookcheck", Rule: "bookcheck_" + f.Rule, Severity: SeverityError,
				Chapters: f.Chapters, Evidence: f.Evidence,
				Message: f.Message, Suggestion: "先在 /verify 中修复该阻塞项",
			})
		}
		for _, f := range bc.Findings {
			if f.Blocking() {
				continue
			}
			if f.Severity == domain.SeverityWarning {
				report.Findings = append(report.Findings, Finding{
					Category: "bookcheck", Rule: "bookcheck_" + f.Rule, Severity: SeverityWarning,
					Chapters: f.Chapters, Evidence: f.Evidence, Message: f.Message,
				})
			}
		}
	} else if err != nil {
		report.Notes = append(report.Notes, "BookCheck 执行失败："+err.Error())
	}

	sort.SliceStable(report.Findings, func(i, j int) bool {
		ri, rj := sevRank(report.Findings[i].Severity), sevRank(report.Findings[j].Severity)
		if ri != rj {
			return ri < rj
		}
		if report.Findings[i].Category != report.Findings[j].Category {
			return report.Findings[i].Category < report.Findings[j].Category
		}
		return report.Findings[i].Rule < report.Findings[j].Rule
	})
	for _, f := range report.Findings {
		switch f.Severity {
		case SeverityError:
			report.Summary.Errors++
		case SeverityWarning:
			report.Summary.Warnings++
		default:
			report.Summary.Infos++
		}
	}
	switch {
	case report.Summary.Errors > 0:
		report.Verdict = "block"
	case report.Summary.Warnings > 0:
		report.Verdict = "warning"
	default:
		report.Verdict = "pass"
	}
	return report, nil
}

func completedChapters(progress *domain.Progress) []int {
	if progress == nil {
		return nil
	}
	return progress.CompletedChapters
}

func sevRank(s Severity) int {
	switch s {
	case SeverityError:
		return 0
	case SeverityWarning:
		return 1
	default:
		return 2
	}
}

func countWords(s string) int {
	n := 0
	for _, r := range s {
		switch r {
		case ' ', '\t', '\n', '\r', '　':
			continue
		default:
			n++
		}
	}
	return n
}

func scanText(text, category, rulePrefix string, chapter int) []Finding {
	var findings []Finding
	if strings.TrimSpace(text) == "" {
		return nil
	}
	for _, group := range builtinGroups {
		ruleName := group.rule
		if category == "metadata" {
			ruleName = "metadata_" + group.rule
		}
		for _, t := range group.terms {
			idx := strings.Index(text, t.term)
			if idx < 0 {
				continue
			}
			count := strings.Count(text, t.term)
			f := Finding{
				Category: group.category, Rule: ruleName, Severity: t.severity,
				Message:    fmt.Sprintf("命中高风险词「%s」%d 次", t.term, count),
				Evidence:   evidenceAround(text, idx, len(t.term)),
				Suggestion: t.suggestion,
			}
			if chapter > 0 {
				f.Chapters = []int{chapter}
			}
			findings = append(findings, f)
		}
	}
	for _, p := range adPatterns {
		loc := p.re.FindStringIndex(text)
		if loc == nil {
			continue
		}
		sev := SeverityWarning
		if category == "metadata" {
			sev = SeverityError
		}
		f := Finding{
			Category: "advertising", Rule: p.rule, Severity: sev,
			Message: p.message, Evidence: evidenceAround(text, loc[0], loc[1]-loc[0]),
			Suggestion: p.suggestion,
		}
		if category == "metadata" {
			f.Rule = "metadata_" + p.rule
		}
		if chapter > 0 {
			f.Chapters = []int{chapter}
		}
		findings = append(findings, f)
	}
	return findings
}

func evidenceAround(text string, start, length int) string {
	r := []rune(text)
	// start/length 来自字节坐标，换算成 rune 坐标。
	runeStart := 0
	for i := range text {
		if i >= start {
			break
		}
		runeStart++
	}
	runeLen := len([]rune(text[start : start+length]))
	from := runeStart - 30
	if from < 0 {
		from = 0
	}
	to := runeStart + runeLen + 30
	if to > len(r) {
		to = len(r)
	}
	s := string(r[from:to])
	s = strings.ReplaceAll(s, "\n", " ")
	if from > 0 {
		s = "…" + s
	}
	if to < len(r) {
		s += "…"
	}
	return s
}

// SaveReport 落盘 meta/compliance.json 与 meta/compliance.md。
func SaveReport(st *store.Store, report *Report) error {
	if st == nil || report == nil {
		return nil
	}
	base := st.Dir()
	if err := os.MkdirAll(filepath.Join(base, "meta"), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(base, reportJSONPath), append(data, '\n')); err != nil {
		return err
	}
	return writeAtomic(filepath.Join(base, reportMDPath), []byte(RenderMarkdown(report)))
}

// LoadReport 读取最近一次合规报告。
func LoadReport(st *store.Store) (*Report, error) {
	if st == nil {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(st.Dir(), reportJSONPath))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var r Report
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// LoadFailures 读取历史投稿失败记录。
func LoadFailures(st *store.Store) ([]SubmissionFailure, error) {
	if st == nil {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(st.Dir(), failuresPath))
	if err != nil {
		if os.IsNotExist(err) {
			return []SubmissionFailure{}, nil
		}
		return nil, err
	}
	var out []SubmissionFailure
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []SubmissionFailure{}
	}
	return out, nil
}

// RecordFailure 记录一次投稿失败（平台 + 作者自己的猜测/备注，可空），供复检时回看。
func RecordFailure(st *store.Store, platform, reason string) ([]SubmissionFailure, error) {
	if st == nil {
		return nil, fmt.Errorf("compliance: store is nil")
	}
	history, err := LoadFailures(st)
	if err != nil {
		return nil, err
	}
	history = append(history, SubmissionFailure{
		Time:     time.Now().Format(time.RFC3339),
		Platform: strings.TrimSpace(platform),
		Note:     strings.TrimSpace(reason),
	})
	data, err := json.MarshalIndent(history, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(st.Dir(), "meta"), 0o755); err != nil {
		return nil, err
	}
	if err := writeAtomic(filepath.Join(st.Dir(), failuresPath), append(data, '\n')); err != nil {
		return nil, err
	}
	return history, nil
}

func writeAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// RenderMarkdown 把报告渲染为人读清单。
func RenderMarkdown(r *Report) string {
	if r == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# 投稿合规自检报告\n\n")
	fmt.Fprintf(&b, "- 生成时间：%s\n", r.GeneratedAt)
	if r.Platform != "" {
		fmt.Fprintf(&b, "- 目标平台：%s\n", r.Platform)
	}
	fmt.Fprintf(&b, "- 结论：**%s**（错误 %d / 警告 %d / 提示 %d）\n\n",
		verdictLabel(r.Verdict), r.Summary.Errors, r.Summary.Warnings, r.Summary.Infos)
	if cmp := r.Comparison; cmp != nil {
		if cmp.FirstReport {
			fmt.Fprintf(&b, "> 复检对比：这是首份自检报告（当前共 %d 项风险）。修改后再次自检/复检可看到新增与已消除项。\n\n", cmp.Remaining)
		} else {
			fmt.Fprintf(&b, "## 相对上次自检的变化\n\n")
			fmt.Fprintf(&b, "- 上次结论：%s → 本次：%s\n", cmp.PreviousVerdict, r.Verdict)
			fmt.Fprintf(&b, "- 新增 %d 项 · 已消除 %d 项 · 仍存在 %d 项\n", len(cmp.New), len(cmp.Resolved), cmp.Remaining)
			for _, f := range cmp.New {
				fmt.Fprintf(&b, "  - [新增][%s] %s", f.Severity, f.Message)
				if len(f.Chapters) > 0 {
					fmt.Fprintf(&b, "（第 %d 章）", f.Chapters[0])
				}
				b.WriteString("\n")
			}
			for _, f := range cmp.Resolved {
				fmt.Fprintf(&b, "  - [已消除][%s] %s", f.Severity, f.Message)
				if len(f.Chapters) > 0 {
					fmt.Fprintf(&b, "（第 %d 章）", f.Chapters[0])
				}
				b.WriteString("\n")
			}
			b.WriteString("\n")
		}
	}
	for _, note := range r.Notes {
		fmt.Fprintf(&b, "> %s\n", note)
	}
	if len(r.Findings) == 0 {
		b.WriteString("未发现投稿合规风险。\n")
		return b.String()
	}
	for _, f := range r.Findings {
		fmt.Fprintf(&b, "- [%s][%s] %s", f.Severity, f.Category, f.Message)
		if len(f.Chapters) > 0 {
			b.WriteString(fmt.Sprintf("（第 %d 章）", f.Chapters[0]))
		}
		b.WriteString("\n")
		if f.Evidence != "" {
			fmt.Fprintf(&b, "  - 证据：%s\n", f.Evidence)
		}
		if f.Suggestion != "" {
			fmt.Fprintf(&b, "  - 建议：%s\n", f.Suggestion)
		}
	}
	return b.String()
}

func verdictLabel(v string) string {
	switch v {
	case "block":
		return "不建议直接投稿（存在高风险项）"
	case "warning":
		return "可投稿但建议先处理警告项"
	default:
		return "通过"
	}
}
