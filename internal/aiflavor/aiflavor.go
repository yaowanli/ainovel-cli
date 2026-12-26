// Package aiflavor 对单章正文做确定性的"AI 味"指标计算，产出纯事实报告。
//
// 边界（docs/architecture.md 合宪约束）：
//   - 只做计数、比率、离散度，不做语义判断，不产出 verdict；
//   - 分数只用于排序与展示，不写回 Progress、不触发自动返工、不参与 Route；
//   - 对话标签、成语、排比都是**近似识别**（正则不做句法分析），
//     价值来自"与本书自身已完成章节的纵向对比"，而不是绝对精度。
package aiflavor

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/voocel/ainovel-cli/internal/rules"
)

// Version 是报告格式版本。字段语义变化时递增，历史 jsonl 按版本解释。
const Version = "ai_flavor.v1"

// minBaseline 是出 Overall 所需的最少基线章数。与 stylestat.minChapters 同口径：
// 样本太小频率没有意义，此时只给原始指标、不给分数。
const minBaseline = 5

// dimensionKeys 是固定输出顺序，保证同一输入的报告逐字节可比（jsonl 去重与 A/B 依赖这点）。
var dimensionKeys = []string{"vocab", "syntax", "dialogue", "cross"}

// dimensionWeights 是 Overall 的维度权重：对话权重最高（用户最痛的是"对话假"）。
var dimensionWeights = map[string]float64{
	"vocab":    0.25,
	"syntax":   0.25,
	"dialogue": 0.30,
	"cross":    0.20,
}

// Input 是一次分析的输入。Baseline 为本书其他已完成章节的正文（不含本章更准确）。
// Rules 是本书当前结构化规则：违规计数直接复用 rules.Check 的既有事实口径，
// 不在这里另立一套"禁用词"表。
type Input struct {
	Chapter  int
	Text     string
	Baseline []string
	Rules    rules.Structured
}

// Metric 是一条原始指标。Value 恒为确定性计算结果。
type Metric struct {
	Key   string  `json:"key"`
	Label string  `json:"label"`
	Value float64 `json:"value"`
	Unit  string  `json:"unit,omitempty"`
	// Higher 为 true 表示该指标越高越像 AI；false 表示越低越像 AI（如句子长度离散度）。
	Higher bool `json:"higher_is_ai"`
}

// Dimension 是一个维度的汇总。Score < 0 表示基线不足、暂不出分。
type Dimension struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	Score   int      `json:"score"`
	Metrics []Metric `json:"metrics"`
}

// Report 是单章报告。Overall < 0 表示基线不足、暂不出总分。
type Report struct {
	Version    string      `json:"version"`
	Chapter    int         `json:"chapter"`
	Hash       string      `json:"hash"`
	Overall    int         `json:"overall"`
	Dimensions []Dimension `json:"dimensions"`
	Baseline   Baseline    `json:"baseline"`
}

// Baseline 记录本次打分所用基线的规模。
type Baseline struct {
	Chapters int  `json:"chapters"`
	Enough   bool `json:"enough"`
	Min      int  `json:"min"`
}

// ReportKey 是 jsonl 去重键：同章同正文内容只保留一条。
func (r Report) ReportKey() string { return ChapterKey(r.Chapter, r.Hash) }

// ChapterKey 组合章号与正文哈希，作为落盘去重键。
func ChapterKey(chapter int, hash string) string {
	return strings.Join([]string{strings.TrimSpace(hash), itoa(chapter)}, "|")
}

// Analyze 计算单章报告。纯函数：不读文件、不调用模型。
func Analyze(in Input) Report {
	text := strings.TrimSpace(in.Text)
	hash := hashText(text)
	report := Report{
		Version:  Version,
		Chapter:  in.Chapter,
		Hash:     hash,
		Overall:  -1,
		Baseline: Baseline{Chapters: len(in.Baseline), Min: minBaseline},
	}

	cur := computeStats(text, in.Rules)
	// 复读率必须对着基线算，不属于单章可独立完成的统计，故在这里补一步。
	cur.repeatedRatio = repeatedAgainst(text, in.Baseline)
	baseStats := make([]chapterStats, 0, len(in.Baseline))
	for _, b := range in.Baseline {
		baseStats = append(baseStats, computeStats(b, in.Rules))
	}
	report.Baseline.Enough = len(baseStats) >= minBaseline
	for _, dim := range dimensions() {
		report.Dimensions = append(report.Dimensions, buildDimension(dim, cur, baseStats, report.Baseline.Enough))
	}
	if report.Baseline.Enough {
		report.Overall = weightedOverall(report.Dimensions)
	}
	return report
}

// dimension 描述一个维度的指标集与展示名。
type dimension struct {
	key, label string
	metrics    []metric
}

// metric 描述一条指标的取值方式与"像 AI"的方向。
type metric struct {
	key, label, unit string
	higherIsAI       bool
	value            func(st chapterStats) float64
}

func dimensions() []dimension {
	return []dimension{
		{
			key: "vocab", label: "词汇与套句",
			metrics: []metric{
				{"rule_violation_density", "规则违规密度", "处/千字", true, func(s chapterStats) float64 { return perThousand(s.ruleViolations, s.runes) }},
				{"idiom_density", "四字格密度", "个/千字", true, func(s chapterStats) float64 { return perThousand(s.idioms, s.runes) }},
				{"cliche_density", "套话密度", "处/千字", true, func(s chapterStats) float64 { return perThousand(s.cliches, s.runes) }},
				{"simile_density", "明喻密度", "处/千字", true, func(s chapterStats) float64 { return perThousand(s.similes, s.runes) }},
				{"correction_density", "矫正句密度", "处/千字", true, func(s chapterStats) float64 { return perThousand(s.corrections, s.runes) }},
			},
		},
		{
			key: "syntax", label: "句式与节奏",
			metrics: []metric{
				{"sentence_cv", "句长离散度", "", false, func(s chapterStats) float64 { return s.sentenceCV }},
				{"short_sentence_ratio", "短句占比", "", false, func(s chapterStats) float64 { return s.shortRatio }},
				{"long_sentence_ratio", "长句占比(>50字)", "", true, func(s chapterStats) float64 {
					if s.sentences == 0 {
						return 0
					}
					return float64(s.longSentences) / float64(s.sentences)
				}},
				{"sequential_connector_density", "流水账连接词密度", "处/千字", true, func(s chapterStats) float64 { return perThousand(s.sequentialConnectors, s.runes) }},
				{"triple_parallel", "三连排比", "处/千字", true, func(s chapterStats) float64 { return perThousand(s.parallels, s.runes) }},
			},
		},
		{
			key: "dialogue", label: "对话",
			metrics: []metric{
				{"quote_ratio", "台词句占比", "", true, func(s chapterStats) float64 { return s.quoteRatio }},
				{"tag_ratio", "标签句占比", "", true, func(s chapterStats) float64 { return s.tagRatio }},
				{"tag_verb_diversity", "标签动词多样性", "", false, func(s chapterStats) float64 { return s.tagDiversity }},
				{"line_length_cv", "台词长度离散度", "", false, func(s chapterStats) float64 { return s.lineCV }},
				{"emotion_tag_density", "情绪标签对白密度", "处/千字", true, func(s chapterStats) float64 { return perThousand(s.emotionTags, s.runes) }},
			},
		},
		{
			key: "cross", label: "跨章重复",
			metrics: []metric{
				{"repeated_sentence_ratio", "逐字复读句占比", "", true, func(s chapterStats) float64 { return s.repeatedRatio }},
				{"opening_time", "章首时间起手", "", true, func(s chapterStats) float64 { return s.openingTime }},
				{"ending_short", "章末短句收束", "", true, func(s chapterStats) float64 { return s.endingShort }},
			},
		},
	}
}

func buildDimension(dim dimension, cur chapterStats, base []chapterStats, enough bool) Dimension {
	out := Dimension{Key: dim.key, Label: dim.label, Score: -1}
	scores := make([]int, 0, len(dim.metrics))
	for _, m := range dim.metrics {
		val := round2(m.value(cur))
		out.Metrics = append(out.Metrics, Metric{Key: m.key, Label: m.label, Value: val, Unit: m.unit, Higher: m.higherIsAI})
		if !enough {
			continue
		}
		values := make([]float64, 0, len(base))
		for _, b := range base {
			values = append(values, m.value(b))
		}
		scores = append(scores, scoreAgainst(m.value(cur), values, m.higherIsAI))
	}
	if len(scores) > 0 {
		out.Score = meanInt(scores)
	}
	return out
}

// scoreAgainst 把单章指标与基线分布比较：z-score 线性映射到 0-100，50 = 与本书常态持平。
// 标准差为 0 时（基线恒定），高于均值记 70、低于均值记 30、相等记 50。
func scoreAgainst(value float64, base []float64, higherIsAI bool) int {
	if len(base) == 0 {
		return -1
	}
	mean, std := meanStd(base)
	z := 0.0
	switch {
	case std > 1e-9:
		z = (value - mean) / std
	case math.Abs(value-mean) > 1e-9:
		if value > mean {
			z = 1
		} else {
			z = -1
		}
	}
	if !higherIsAI {
		z = -z
	}
	return clampScore(int(math.Round(50 + 12*z)))
}

func weightedOverall(dims []Dimension) int {
	total, weight := 0.0, 0.0
	for _, d := range dims {
		if d.Score < 0 {
			continue
		}
		w, ok := dimensionWeights[d.Key]
		if !ok {
			continue
		}
		total += float64(d.Score) * w
		weight += w
	}
	if weight == 0 {
		return -1
	}
	return clampScore(int(math.Round(total / weight)))
}

// chapterStats 是一章的全部原始计数。所有指标都从这里派生，保证口径一致。
type chapterStats struct {
	runes          int
	sentences      int
	ruleViolations int
	idioms         int
	cliches        int
	similes        int
	corrections    int
	parallels      int

	sentenceCV float64
	shortRatio float64

	longSentences        int
	sequentialConnectors int
	emotionTags          int

	quotes       int
	tagged       int
	tagVerbs     map[string]struct{}
	lineCV       float64
	quoteRatio   float64
	tagRatio     float64
	tagDiversity float64

	repeatedRatio float64
	openingTime   float64
	endingShort   float64
}

var (
	// sentenceSplit 按中文句末标点与换行切句；不用句号后面的空格，中文没有词间空格。
	sentenceSplit = regexp.MustCompile(`[。！？!?]+|\n+`)
	// clauseSplit 按逗号/顿号/分号切分句内小句，用于排比与四字格近似。
	clauseSplit           = regexp.MustCompile(`[，,、；;]+`)
	idiomRe               = regexp.MustCompile(`[\p{Han}]{4}`)
	clicheRe              = regexp.MustCompile(`一种说不出的|说不清[的道]|的意义在于|真正的[^。！？\n]{1,10}是|不禁|不由自主|若有所思|微微一笑|深吸一口气`)
	simileRe              = regexp.MustCompile(`像一|仿佛|如同|宛如|好似`)
	correctionRe          = regexp.MustCompile(`不是[^。！？\n]{1,24}?[，、]?(?:而)?是`)
	quoteRe               = regexp.MustCompile("[“「『\"]([^”」』\"]*)[”」』\"]")
	tagVerbRe             = regexp.MustCompile(`(说道|说|问道|问|答道|答|喊道|喊|叫道|叫|笑道|笑|叹道|叹|低声道|低声|沉声道|沉声|开口道|开口|应道|应|嚷道|嚷|咕哝|嘟囔|喃喃)`)
	openingTimeRe         = regexp.MustCompile(`^(?:第[一二三四五六七八九十百千0-9]+天|次日|翌日|第二天|清晨|黎明|天亮|入夜|夜里|深夜|黄昏|傍晚|午后|早晨|那天|这天)`)
	sequentialConnectorRe = regexp.MustCompile(`然后|接着|随后|紧接着|接下来`)
	emotionTagRe          = regexp.MustCompile(`(?:愤怒|生气|高兴|开心|伤心|难过|惊讶|恐惧|害怕|紧张|焦急|激动|痛苦|兴奋)(?:地)?(?:说|道|问|答|喊|叫|笑|哭|嚷|叹)`)
)

// longSentenceRunes 与网文断句参考线一致：单句超过 50 字计入长句事实。
const longSentenceRunes = 50

// tagVerbs 是"标签动词"白名单，用于多样性统计（避免把普通动词算进去）。
var tagVerbs = []string{
	"说道", "问道", "答道", "喊道", "叫道", "笑道", "叹道", "低声道", "沉声道", "开口道", "应道", "嚷道",
	"说", "问", "答", "喊", "叫", "笑", "叹", "低声", "沉声", "开口", "应", "嚷", "咕哝", "嘟囔", "喃喃",
}

func computeStats(text string, ruleSet rules.Structured) chapterStats {
	var s chapterStats
	s.runes = utf8.RuneCountInString(text)
	if s.runes == 0 {
		return s
	}
	s.ruleViolations = len(rules.Check(text, ruleSet))
	s.idioms = len(idiomRe.FindAllStringIndex(text, -1))
	s.cliches = len(clicheRe.FindAllStringIndex(text, -1))
	s.similes = len(simileRe.FindAllStringIndex(text, -1))
	s.corrections = len(correctionRe.FindAllStringIndex(text, -1))
	s.sequentialConnectors = len(sequentialConnectorRe.FindAllStringIndex(text, -1))
	s.emotionTags = len(emotionTagRe.FindAllStringIndex(text, -1))

	sentences := splitNonEmpty(sentenceSplit.Split(text, -1))
	s.sentences = len(sentences)
	if s.sentences > 0 {
		lengths := make([]float64, 0, s.sentences)
		short := 0
		for _, sentence := range sentences {
			n := float64(utf8.RuneCountInString(sentence))
			lengths = append(lengths, n)
			if n <= 12 {
				short++
			}
			if utf8.RuneCountInString(sentence) > longSentenceRunes {
				s.longSentences++
			}
			// 三连排比近似：句内三个以上连续小句长度相近（±2 字）。
			if hasTripleParallel(sentence) {
				s.parallels++
			}
		}
		s.sentenceCV = coefficientOfVariation(lengths)
		s.shortRatio = round2(float64(short) / float64(s.sentences))
	}

	// 对话：引号内容视为台词；引号前后同一句内出现标签动词视为"有标签"。
	//
	// 不能按句切分后再找"同时含引号与标签动词的句子"：中文对话常见
	// `“你来了。”他说道。`，句号会把引号与标签切开，那样标签率会恒为 0。
	// 这里以引号配对为锚点，向前看句首、向后看到句末，各自裁剪句子边界。
	s.tagVerbs = make(map[string]struct{}, 8)
	quotes := quoteRe.FindAllStringSubmatchIndex(text, -1)
	s.quotes = len(quotes)
	lineLens := make([]float64, 0, s.quotes)
	if s.sentences > 0 {
		s.quoteRatio = round2(float64(s.quotes) / float64(s.sentences))
	}
	for _, m := range quotes {
		line := strings.TrimSpace(text[m[2]:m[3]])
		lineLens = append(lineLens, float64(utf8.RuneCountInString(line)))

		verb := findTagVerb(sentenceAroundQuote(text, m[0], m[1]))
		if verb == "" {
			continue
		}
		s.tagged++
		s.tagVerbs[verb] = struct{}{}
	}
	if s.quotes > 0 {
		s.lineCV = coefficientOfVariation(lineLens)
		s.tagRatio = round2(float64(s.tagged) / float64(s.quotes))
	}
	if s.tagged > 0 {
		s.tagDiversity = round2(float64(len(s.tagVerbs)) / float64(s.tagged))
	}

	s.openingTime = boolToFloat(openingTimeRe.MatchString(strings.TrimSpace(text)))
	s.endingShort = boolToFloat(endingIsShort(text))
	return s
}

// repeatedAgainst 计算与基线逐字重复的句子占比，需要基线，故单独一步而非放进 computeStats。
func repeatedAgainst(text string, baseline []string) float64 {
	sentences := splitNonEmpty(sentenceSplit.Split(text, -1))
	if len(sentences) == 0 {
		return 0
	}
	seen := make(map[string]struct{}, 1024)
	for _, b := range baseline {
		for _, sentence := range splitNonEmpty(sentenceSplit.Split(b, -1)) {
			sentence = normalSentence(sentence)
			// 太短的句子（如"他说"）重复是正常的，不计入复读。
			if utf8.RuneCountInString(sentence) < 12 {
				continue
			}
			seen[sentence] = struct{}{}
		}
	}
	if len(seen) == 0 {
		return 0
	}
	repeated := 0
	for _, sentence := range sentences {
		if _, ok := seen[normalSentence(sentence)]; ok {
			repeated++
		}
	}
	return round2(float64(repeated) / float64(len(sentences)))
}

func normalSentence(s string) string {
	return strings.TrimSpace(strings.Trim(s, "，,、；;：: \t　"))
}

// hasTripleParallel 近似识别"三个以上连续小句、长度相近"的三连排比。
func hasTripleParallel(sentence string) bool {
	clauses := splitNonEmpty(clauseSplit.Split(sentence, -1))
	if len(clauses) < 3 {
		return false
	}
	lengths := make([]int, 0, len(clauses))
	for _, c := range clauses {
		lengths = append(lengths, utf8.RuneCountInString(strings.TrimSpace(c)))
	}
	for i := 0; i+2 < len(lengths); i++ {
		if within(lengths[i], lengths[i+1], 2) && within(lengths[i], lengths[i+2], 2) && lengths[i] >= 3 {
			return true
		}
	}
	return false
}

func within(a, b, tol int) bool {
	d := a - b
	if d < 0 {
		d = -d
	}
	return d <= tol
}

// sentenceAroundQuote 取引号所在的那一句：从引号前最近一个句末标点之后，
// 到引号后最近一个句末标点之前。标签可以在引号前（`他说道：“……”`）
// 也可以在引号后（`“……”他说道。`）。
func sentenceAroundQuote(text string, start, end int) string {
	head := text[:start]
	if i := strings.LastIndexAny(head, "。！？!?\n"); i >= 0 {
		head = head[i+1:]
	}
	tail := text[end:]
	if i := strings.IndexAny(tail, "。！？!?\n"); i >= 0 {
		tail = tail[:i]
	}
	return head + tail
}

func findTagVerb(sentence string) string {
	best := ""
	for _, verb := range tagVerbs {
		if !strings.Contains(sentence, verb) {
			continue
		}
		// 取最长匹配："说道"优先于"说"，避免多样性被短词吞掉。
		if len([]rune(verb)) > len([]rune(best)) {
			best = verb
		}
	}
	return best
}

func endingIsShort(text string) bool {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		return utf8.RuneCountInString(line) <= 30
	}
	return false
}

func splitNonEmpty(parts []string) []string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func coefficientOfVariation(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	mean, std := meanStd(values)
	if mean == 0 {
		return 0
	}
	return round2(std / mean)
}

func meanStd(values []float64) (mean, std float64) {
	if len(values) == 0 {
		return 0, 0
	}
	for _, v := range values {
		mean += v
	}
	mean /= float64(len(values))
	if len(values) == 1 {
		return mean, 0
	}
	var sq float64
	for _, v := range values {
		d := v - mean
		sq += d * d
	}
	return mean, math.Sqrt(sq / float64(len(values)))
}

func meanInt(values []int) int {
	if len(values) == 0 {
		return -1
	}
	sum := 0
	for _, v := range values {
		sum += v
	}
	return clampScore(int(math.Round(float64(sum) / float64(len(values)))))
}

func clampScore(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func perThousand(count, runes int) float64 {
	if runes == 0 {
		return 0
	}
	return round2(float64(count) * 1000 / float64(runes))
}

func round2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}

func boolToFloat(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func hashText(text string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(text)))
	return hex.EncodeToString(sum[:])
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// SortDimensions 按固定维度顺序排序（落盘/展示用），保证输出稳定。
func SortDimensions(dims []Dimension) {
	order := make(map[string]int, len(dimensionKeys))
	for i, key := range dimensionKeys {
		order[key] = i
	}
	sort.SliceStable(dims, func(i, j int) bool {
		return order[dims[i].Key] < order[dims[j].Key]
	})
}
