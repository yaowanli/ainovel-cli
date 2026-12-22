package bookcheck

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/voocel/ainovel-cli/internal/domain"
)

// numericFact 是 hard_facts 中可做确定性数值比对的一条事实。
type numericFact struct {
	entity    string
	field     string
	rawValue  string
	value     float64
	dim       string
	atChapter int
}

// tokenUnitRe 捕获阿拉伯数字及其后的单位；单位只用于维度归类，不做精确单位换算。
var tokenUnitRe = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*(岁|年|个月|月|天|日|小时|分钟|秒|块钱|块|元|万元|亿元|万|亿|人|名|位|个|次|倍|%|公里|米|层)?`)

// chineseNumRe 捕获中文数字及其后的单位。只在带单位或长度 >= 2 时参与比对。
var chineseNumRe = regexp.MustCompile(`[零〇一二两三四五六七八九十百千万亿]+(?:岁|年|个月|月|天|日|小时|分钟|秒|块钱|块|元|万元|亿元|万|亿|人|名|位|个|次|倍|%|公里|米|层)?`)

// checkHardFacts 对数值型 hard_facts 做确定性比对。
// 只检查“同一句同时出现实体 + 字段关键词”的句子，且要求单位维度一致；
// 这是保守策略：宁可漏报，也不要把合法叙述误判成硬事实冲突。
// 冲突以 warning 报告（不阻塞交付），但会在 /verify 与 bookcheck.md 里留痕。
func checkHardFacts(inputs []ChapterInput, contract *domain.BookContract) []domain.Finding {
	if contract == nil || len(contract.HardFacts) == 0 {
		return nil
	}
	allEntities := make([]string, 0, len(contract.HardFacts))
	seenEntity := make(map[string]struct{}, len(contract.HardFacts))
	for _, f := range contract.HardFacts {
		e := strings.TrimSpace(f.Entity)
		if e == "" {
			continue
		}
		if _, ok := seenEntity[e]; !ok {
			seenEntity[e] = struct{}{}
			allEntities = append(allEntities, e)
		}
	}
	sort.Strings(allEntities)

	var facts []numericFact
	for _, f := range contract.HardFacts {
		nf, ok := toNumericFact(f)
		if !ok {
			continue
		}
		facts = append(facts, nf)
	}
	if len(facts) == 0 {
		return nil
	}

	var findings []domain.Finding
	for _, in := range inputs {
		for _, sent := range splitSentences(in.Content) {
			for _, fact := range facts {
				if fact.atChapter > 0 && in.Chapter != fact.atChapter {
					continue
				}
				if !mentionsEntity(sent, fact.entity, allEntities) {
					continue
				}
				if !mentionsField(sent, fact.field) {
					continue
				}
				tokens := extractNumberTokens(sent, fact.dim)
				if len(tokens) == 0 {
					continue
				}
				matched := false
				var conflicts []string
				for _, tok := range tokens {
					if almostEqual(tok.value, fact.value) {
						matched = true
						break
					}
					conflicts = append(conflicts, tok.raw)
				}
				if matched || len(conflicts) == 0 {
					continue
				}
				findings = append(findings, domain.Finding{
					Rule:     "hard_fact_conflict",
					Severity: domain.SeverityWarning,
					Chapters: []int{in.Chapter},
					Evidence: fmt.Sprintf("契约 %s.%s=%s%s；正文：%s", fact.entity, fact.field, fact.rawValue, "", snippet(sent, 80)),
					Message: fmt.Sprintf("第 %d 章 %s 的%s可能与硬事实不符（契约 %s，正文 %s）",
						in.Chapter, fact.entity, fact.field, fact.rawValue, strings.Join(conflicts, "、")),
					RepairKind: domain.RepairFactFix,
				})
			}
		}
	}
	return findings
}

type factToken struct {
	raw   string
	value float64
}

func toNumericFact(f domain.HardFact) (numericFact, bool) {
	entity := strings.TrimSpace(f.Entity)
	field := strings.TrimSpace(f.Field)
	if entity == "" || field == "" {
		return numericFact{}, false
	}
	dim, unitMult := normalizeFactUnit(f.Unit, field)
	if dim == "" {
		return numericFact{}, false
	}
	val, ok := parseFactValue(f.Value)
	if !ok {
		return numericFact{}, false
	}
	return numericFact{
		entity:    entity,
		field:     field,
		rawValue:  strings.TrimSpace(f.Value) + strings.TrimSpace(f.Unit),
		value:     val * unitMult,
		dim:       dim,
		atChapter: f.AtChapter,
	}, true
}

func normalizeFactUnit(unit, field string) (string, float64) {
	u := strings.TrimSpace(unit)
	switch {
	case containsAny(u, "元", "块", "币"):
		return "money", unitMultiplier(u)
	case strings.Contains(u, "岁"):
		return "age", 1
	case strings.Contains(u, "年"):
		return "years", 1
	case containsAny(u, "人", "名", "位", "个"):
		return "count", 1
	case containsAny(u, "天", "日"):
		return "days", 1
	case containsAny(u, "小时", "分钟", "秒"):
		return "time", 1
	case strings.Contains(u, "%"):
		return "percent", 1
	}
	if u != "" {
		return "", 0
	}
	// 未声明 unit 时按字段名推断维度；推断不出就跳过，避免误报。
	switch {
	case strings.Contains(field, "年龄"):
		return "age", 1
	case containsAny(field, "年限", "工龄", "入职"):
		return "years", 1
	case containsAny(field, "工资", "月薪", "薪", "金额", "价", "成本", "房贷", "学费", "费"):
		return "money", 1
	case containsAny(field, "人数", "员工数", "数量", "席位"):
		return "count", 1
	}
	return "", 0
}

func unitMultiplier(unit string) float64 {
	switch {
	case strings.Contains(unit, "亿"):
		return 1e8
	case strings.Contains(unit, "万"):
		return 1e4
	default:
		return 1
	}
}

func parseFactValue(v string) (float64, bool) {
	s := strings.TrimSpace(v)
	if s == "" {
		return 0, false
	}
	// 近似值（30 多岁 / 40 余人 / 约 20）不做硬比对。
	if containsAny(s, "多", "余", "左右", "约", "近", "几", "以上", "以下") {
		return 0, false
	}
	s = strings.NewReplacer(" ", "", "\u3000", "").Replace(s)
	if n, ok := parseArabic(s); ok {
		return n, true
	}
	if n, ok := parseChineseNumber(s); ok {
		return n, true
	}
	return 0, false
}

func parseArabic(s string) (float64, bool) {
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "亿"):
		mult = 1e8
		s = strings.TrimSuffix(s, "亿")
	case strings.HasSuffix(s, "万"):
		mult = 1e4
		s = strings.TrimSuffix(s, "万")
	}
	// 去掉末尾非数字修饰（如 35岁 的“岁”）
	end := 0
	for i, r := range s {
		if (r >= '0' && r <= '9') || r == '.' {
			end = i + len(string(r))
			continue
		}
		break
	}
	if end == 0 {
		return 0, false
	}
	n, err := strconv.ParseFloat(s[:end], 64)
	if err != nil {
		return 0, false
	}
	return n * mult, true
}

var chineseDigits = map[rune]int{
	'零': 0, '〇': 0, '一': 1, '二': 2, '两': 2, '三': 3, '四': 4,
	'五': 5, '六': 6, '七': 7, '八': 8, '九': 9,
}

// parseChineseNumber 解析常见中文数字：三十五、一万七、二十万、一千四百。
func parseChineseNumber(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	total := 0.0
	section := 0.0
	number := 0
	hasNumber := false
	hasUnit := false
	lastUnit := 0.0
	for _, r := range s {
		if r == '万' || r == '亿' {
			section += float64(number)
			if section == 0 {
				section = 1
			}
			mult := 1e4
			if r == '亿' {
				mult = 1e8
			}
			if total == 0 || r == '亿' {
				total = (total + section) * mult
			} else {
				total += section * mult
			}
			section = 0
			number = 0
			hasNumber = false
			hasUnit = true
			lastUnit = mult
			continue
		}
		if d, ok := chineseDigits[r]; ok {
			number = d
			hasNumber = true
			continue
		}
		unit := 0.0
		switch r {
		case '十':
			unit = 10
		case '百':
			unit = 100
		case '千':
			unit = 1000
		default:
			return 0, false
		}
		if !hasNumber {
			number = 1
		}
		section += float64(number) * unit
		number = 0
		hasNumber = false
		hasUnit = true
		lastUnit = unit
	}
	if hasNumber {
		if lastUnit >= 10 && (total > 0 || section == 0) {
			// 口语省略尾单位：一万七 = 17000；“一万七千”会走上面的千分支。
			section += float64(number) * (lastUnit / 10)
		} else {
			section += float64(number)
		}
	}
	total += section
	if !hasNumber && !hasUnit {
		return 0, false
	}
	return total, true
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if sub != "" && strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// mentionsEntity 判断句子是否真的提到了 entity：若更长的实体名（如“陈默女儿”）
// 完整包含了 entity（“陈默”），先屏蔽长实体，避免把“陈默女儿六岁”误判成陈默的年龄。
func mentionsEntity(sentence, entity string, allEntities []string) bool {
	masked := sentence
	for _, other := range allEntities {
		if len([]rune(other)) > len([]rune(entity)) && strings.Contains(other, entity) {
			masked = strings.ReplaceAll(masked, other, "\x00")
		}
	}
	return strings.Contains(masked, entity)
}

func mentionsField(sentence, field string) bool {
	if strings.Contains(sentence, field) {
		return true
	}
	synonyms := fieldSynonyms(field)
	for _, s := range synonyms {
		if strings.Contains(sentence, s) {
			return true
		}
	}
	return false
}

func fieldSynonyms(field string) []string {
	switch {
	case strings.Contains(field, "年龄"):
		return []string{"岁", "年龄"}
	case strings.Contains(field, "入职"), strings.Contains(field, "工龄"):
		return []string{"入职", "工龄"}
	case strings.Contains(field, "工资"), strings.Contains(field, "月薪"), strings.Contains(field, "薪"):
		return []string{"工资", "月薪", "薪资", "薪水"}
	case strings.Contains(field, "房贷"):
		return []string{"房贷", "月供"}
	case strings.Contains(field, "学费"):
		return []string{"学费"}
	case strings.Contains(field, "人数"):
		return []string{"人", "名", "位"}
	case strings.Contains(field, "价格"), strings.Contains(field, "单价"):
		return []string{"单价", "价格", "一年", "万元"}
	}
	return nil
}

func extractNumberTokens(sentence, dim string) []factToken {
	var out []factToken
	add := func(num float64, unit, raw string) {
		tokDim := tokenDimension(unit, dim)
		if tokDim != dim {
			return
		}
		out = append(out, factToken{raw: raw, value: num * unitMultiplier(unit)})
	}
	for _, loc := range tokenUnitRe.FindAllStringSubmatchIndex(sentence, -1) {
		// loc：[fullStart, fullEnd, numStart, numEnd, unitStart, unitEnd]
		if len(loc) < 6 || loc[2] < 0 || loc[3] < 0 {
			continue
		}
		numRaw := sentence[loc[2]:loc[3]]
		unit := ""
		if loc[4] >= 0 && loc[5] >= 0 {
			unit = sentence[loc[4]:loc[5]]
		}
		if unit == "" && dim != "" {
			// 裸数字粒度太粗（可能是年份、编号、章节号），不作为该维度证据。
			continue
		}
		n, err := strconv.ParseFloat(numRaw, 64)
		if err != nil {
			continue
		}
		// 近似修饰：三十五岁多 / 30 余人。必须按匹配结束位置取后缀，
		// 不能用 len(match) 从字符串开头切（匹配不在句首时会错位）。
		after := sentence[loc[1]:]
		if strings.HasPrefix(after, "多") || strings.HasPrefix(after, "余") || strings.HasPrefix(after, "左右") {
			continue
		}
		add(n, unit, sentence[loc[0]:loc[1]])
	}
	for _, loc := range chineseNumRe.FindAllStringIndex(sentence, -1) {
		m := sentence[loc[0]:loc[1]]
		unit := trailingUnit(m)
		core := strings.TrimSuffix(m, unit)
		if unit == "" {
			continue
		}
		if len([]rune(core)) < 2 && !strings.ContainsAny(core, "十百千万亿") {
			continue
		}
		n, ok := parseChineseNumber(core)
		if !ok {
			continue
		}
		after := sentence[loc[1]:]
		if strings.HasPrefix(after, "多") || strings.HasPrefix(after, "余") || strings.HasPrefix(after, "左右") {
			continue
		}
		add(n, unit, m)
	}
	return out
}

var unitSuffixes = []string{"万元", "亿元", "个月", "小时", "分钟", "公里", "块钱", "岁", "年", "月", "天", "日", "秒", "块", "元", "万", "亿", "人", "名", "位", "个", "次", "倍", "%", "米", "层"}

func trailingUnit(s string) string {
	for _, u := range unitSuffixes {
		if strings.HasSuffix(s, u) {
			return u
		}
	}
	return ""
}

// tokenDimension 把正文里的单位归类到与 fact 相同的维度；返回空表示不可比。
func tokenDimension(unit, factDim string) string {
	switch {
	case containsAny(unit, "元", "块"):
		return "money"
	case strings.Contains(unit, "岁"):
		return "age"
	case strings.Contains(unit, "年"):
		return "years"
	case containsAny(unit, "人", "名", "位", "个"):
		return "count"
	case containsAny(unit, "天", "日"):
		return "days"
	case containsAny(unit, "小时", "分钟", "秒"):
		return "time"
	case strings.Contains(unit, "%"):
		return "percent"
	case unit == "万" || unit == "亿":
		// 口语常省略“元/人”：按 fact 维度兼容 money/count。
		if factDim == "money" || factDim == "count" {
			return factDim
		}
	}
	return ""
}

func almostEqual(a, b float64) bool {
	diff := math.Abs(a - b)
	return diff <= 1e-6*math.Max(1, math.Max(math.Abs(a), math.Abs(b)))
}
