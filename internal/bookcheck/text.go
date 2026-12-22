package bookcheck

import (
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/voocel/ainovel-cli/internal/domain"
)

// ChapterInput 是一章参与书级检查的正文快照。
type ChapterInput struct {
	Chapter int
	Title   string
	Content string
}

type paragraph struct {
	chapter int
	index   int
	raw     string
	norm    []rune
	normStr string
}

type sentence struct {
	chapter int
	normStr string
}

// normalizeKeepAlnum 去掉空白、标点、引号与 Markdown 符号，仅保留字母/数字/汉字。
// 用于逐字重复比较：同一段文字只要标点或换行不同，仍应被识别为重复。
func normalizeKeepAlnum(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

// bodyLines 返回去掉章标题后的正文非空行。章标题以首个非空行的 '#' 识别。
func bodyLines(content string) []string {
	raw := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	var lines []string
	seenContent := false
	for _, line := range raw {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if !seenContent {
			seenContent = true
			if strings.HasPrefix(t, "#") {
				continue
			}
		}
		lines = append(lines, t)
	}
	return lines
}

// splitSentences 按中文句末标点与换行切句；过滤空句。
func splitSentences(content string) []string {
	lines := bodyLines(content)
	var out []string
	for _, line := range lines {
		cur := strings.Builder{}
		for _, r := range line {
			switch r {
			case '。', '！', '？', '!', '?', '；', ';':
				if s := strings.TrimSpace(cur.String()); s != "" {
					out = append(out, s)
				}
				cur.Reset()
			default:
				cur.WriteRune(r)
			}
		}
		if s := strings.TrimSpace(cur.String()); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// paragraphs 把正文按非空行切成段落，跳过章标题与过短行。
func paragraphs(in ChapterInput, minNormRunes int) []paragraph {
	lines := bodyLines(in.Content)
	out := make([]paragraph, 0, len(lines))
	for i, line := range lines {
		normStr := normalizeKeepAlnum(line)
		norm := []rune(normStr)
		if len(norm) < minNormRunes {
			continue
		}
		out = append(out, paragraph{
			chapter: in.Chapter,
			index:   i,
			raw:     line,
			norm:    norm,
			normStr: normStr,
		})
	}
	return out
}

func snippet(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

type repeatRuleMatch struct {
	allowed bool
	reason  string
	rule    int
}

type repeatUsageKey struct {
	rule int
	a    int
	b    int
}

// repeatMatcher 把契约的 allow_repeats 预编译成可复用匹配器：
//   - exact=true 要求规范化后完整相等，适合固定短句/口号；
//   - 默认只允许重复文本包含 Text（短语级），不再反向放行任意短句；
//   - pattern 用正则匹配原文；
//   - max_occurrences 限制同一对章使用同一规则的次数（0 不限制）。
type repeatMatcher struct {
	allows   []domain.RepeatAllow
	patterns []*regexp.Regexp
	usage    map[repeatUsageKey]int
}

func newRepeatMatcher(c *domain.BookContract) *repeatMatcher {
	m := &repeatMatcher{usage: make(map[repeatUsageKey]int)}
	if c == nil {
		return m
	}
	m.allows = c.AllowRepeats
	m.patterns = make([]*regexp.Regexp, len(m.allows))
	for i, allow := range m.allows {
		if strings.TrimSpace(allow.Pattern) == "" {
			continue
		}
		re, err := regexp.Compile(allow.Pattern)
		if err == nil {
			m.patterns[i] = re
		}
	}
	return m
}

// find 返回某对章节与某段重复文本命中的 allow 规则；不消耗 max_occurrences 配额。
func (m *repeatMatcher) find(chA, chB int, text string) repeatRuleMatch {
	if m == nil || len(m.allows) == 0 {
		return repeatRuleMatch{rule: -1}
	}
	if chA > chB {
		chA, chB = chB, chA
	}
	normText := normalizeKeepAlnum(text)
	for i, allow := range m.allows {
		if !allowCoversPair(allow, chA, chB) {
			continue
		}
		matched := false
		hasConstraint := false
		if strings.TrimSpace(allow.Text) != "" {
			hasConstraint = true
			allowNorm := normalizeKeepAlnum(allow.Text)
			if allowNorm == "" {
				continue
			}
			if allow.Exact {
				matched = normText == allowNorm
			} else {
				matched = strings.Contains(normText, allowNorm)
			}
			if !matched {
				continue
			}
		}
		if re := m.patterns[i]; re != nil {
			hasConstraint = true
			if !re.MatchString(text) && !re.MatchString(normText) {
				continue
			}
			matched = true
		}
		if !hasConstraint || !matched {
			continue
		}
		return repeatRuleMatch{allowed: true, reason: allow.Reason, rule: i}
	}
	return repeatRuleMatch{rule: -1}
}

// claim 在匹配成功且未超过 max_occurrences 时消耗一次配额。
func (m *repeatMatcher) claim(chA, chB int, text string) repeatRuleMatch {
	res := m.find(chA, chB, text)
	if !res.allowed {
		return res
	}
	if chA > chB {
		chA, chB = chB, chA
	}
	max := m.allows[res.rule].MaxOccurrences
	if max <= 0 {
		return res
	}
	key := repeatUsageKey{rule: res.rule, a: chA, b: chB}
	if m.usage[key] >= max {
		return repeatRuleMatch{allowed: false, rule: -1}
	}
	m.usage[key]++
	return res
}

func allowCoversPair(allow domain.RepeatAllow, chA, chB int) bool {
	hasA, hasB := false, false
	for _, ch := range allow.Chapters {
		if ch == chA {
			hasA = true
		}
		if ch == chB {
			hasB = true
		}
	}
	return hasA && hasB
}

type chapterPair struct{ a, b int }

func sortPair(a, b int) chapterPair {
	if a > b {
		a, b = b, a
	}
	return chapterPair{a, b}
}

// findExactParagraphDuplicates 找出跨章逐字重复段落，按章节对聚合。
func findExactParagraphDuplicates(inputs []ChapterInput, contract *domain.BookContract, cfg Config) ([]domain.Finding, int) {
	byNorm := make(map[string][]*paragraph)
	for _, in := range inputs {
		for _, p := range paragraphs(in, cfg.DupBlockMinRunes) {
			pp := p
			byNorm[pp.normStr] = append(byNorm[pp.normStr], &pp)
		}
	}
	norms := make([]string, 0, len(byNorm))
	for norm := range byNorm {
		norms = append(norms, norm)
	}
	sort.Strings(norms)
	matcher := newRepeatMatcher(contract)

	type agg struct {
		count    int
		evidence string
		reason   string
	}
	type key2 struct {
		pair    chapterPair
		allowed bool
	}
	mixed := make(map[key2]*agg)
	for _, norm := range norms {
		group := byNorm[norm]
		if len(group) < 2 {
			continue
		}
		for i := 0; i < len(group); i++ {
			for j := i + 1; j < len(group); j++ {
				if group[i].chapter == group[j].chapter {
					continue
				}
				key := sortPair(group[i].chapter, group[j].chapter)
				res := matcher.claim(key.a, key.b, norm)
				k := key2{pair: key, allowed: res.allowed}
				ag := mixed[k]
				if ag == nil {
					ag = &agg{evidence: snippet(group[i].raw, 60)}
					mixed[k] = ag
				}
				ag.count++
				ag.reason = res.reason
			}
		}
	}

	keys := make([]key2, 0, len(mixed))
	for k := range mixed {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].pair.a != keys[j].pair.a {
			return keys[i].pair.a < keys[j].pair.a
		}
		if keys[i].pair.b != keys[j].pair.b {
			return keys[i].pair.b < keys[j].pair.b
		}
		return !keys[i].allowed && keys[j].allowed
	})

	var findings []domain.Finding
	total := 0
	for _, k := range keys {
		ag := mixed[k]
		if !k.allowed {
			total += ag.count
		}
		sev := domain.SeverityCritical
		msg := "跨章逐字重复段落"
		repair := domain.RepairCompress
		if k.allowed {
			sev = domain.SeverityInfo
			msg = "契约允许的跨章重复段落：" + ag.reason
			repair = ""
		}
		findings = append(findings, domain.Finding{
			Rule:       "duplicate_paragraph",
			Severity:   sev,
			Chapters:   []int{k.pair.a, k.pair.b},
			Evidence:   ag.evidence,
			Message:    msg + "（" + itoa(ag.count) + " 处）",
			RepairKind: repair,
		})
	}
	return findings, total
}

// findNearDuplicateParagraphs 用 8-gram Jaccard 找出近似重复段落，按章节对聚合。
func findNearDuplicateParagraphs(inputs []ChapterInput, contract *domain.BookContract, cfg Config) []domain.Finding {
	var all []paragraph
	for _, in := range inputs {
		all = append(all, paragraphs(in, cfg.NearDupMinRunes)...)
	}
	shingleSets := make([]map[string]struct{}, len(all))
	postings := make(map[string][]int)
	for i := range all {
		set := make(map[string]struct{}, len(all[i].norm))
		for start := 0; start+8 <= len(all[i].norm); start++ {
			gram := string(all[i].norm[start : start+8])
			set[gram] = struct{}{}
		}
		shingleSets[i] = set
		for gram := range set {
			postings[gram] = append(postings[gram], i)
		}
	}

	overlap := make(map[chapterPair]int)
	grams := make([]string, 0, len(postings))
	for gram := range postings {
		grams = append(grams, gram)
	}
	sort.Strings(grams)
	for _, gram := range grams {
		ids := postings[gram]
		if len(ids) < 2 || len(ids) > 400 {
			continue
		}
		for x := 0; x < len(ids); x++ {
			for y := x + 1; y < len(ids); y++ {
				if all[ids[x]].chapter == all[ids[y]].chapter {
					continue
				}
				// 逐字重复由 duplicate_paragraph 负责，避免同一条长段被报两次。
				if all[ids[x]].normStr == all[ids[y]].normStr {
					continue
				}
				overlap[sortPair(ids[x], ids[y])]++
			}
		}
	}

	type agg struct {
		count    int
		evidence string
		score    float64
		allowed  bool
		reason   string
	}
	pairs := make(map[chapterPair]*agg)
	paraPairs := make([]chapterPair, 0, len(overlap))
	for paraPair := range overlap {
		paraPairs = append(paraPairs, paraPair)
	}
	sort.Slice(paraPairs, func(i, j int) bool {
		if paraPairs[i].a != paraPairs[j].a {
			return paraPairs[i].a < paraPairs[j].a
		}
		return paraPairs[i].b < paraPairs[j].b
	})
	matcher := newRepeatMatcher(contract)
	for _, paraPair := range paraPairs {
		a, b := paraPair.a, paraPair.b
		setA, setB := shingleSets[a], shingleSets[b]
		inter := 0
		for gram := range setA {
			if _, ok := setB[gram]; ok {
				inter++
			}
		}
		union := len(setA) + len(setB) - inter
		if union == 0 {
			continue
		}
		score := float64(inter) / float64(union)
		if score < cfg.NearDupJaccard {
			continue
		}
		key := sortPair(all[a].chapter, all[b].chapter)
		res := matcher.claim(key.a, key.b, all[a].raw)
		ag := pairs[key]
		if ag == nil {
			ag = &agg{evidence: snippet(all[a].raw, 60), score: score}
			pairs[key] = ag
		}
		if !res.allowed {
			ag.count++
			if score > ag.score {
				ag.score = score
				ag.evidence = snippet(all[a].raw, 60)
			}
		} else {
			ag.allowed = true
			ag.reason = res.reason
		}
	}

	keys := make([]chapterPair, 0, len(pairs))
	for k := range pairs {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].a != keys[j].a {
			return keys[i].a < keys[j].a
		}
		return keys[i].b < keys[j].b
	})
	var findings []domain.Finding
	for _, k := range keys {
		ag := pairs[k]
		if ag.count == 0 && ag.allowed {
			findings = append(findings, domain.Finding{
				Rule:     "near_duplicate_paragraph",
				Severity: domain.SeverityInfo,
				Chapters: []int{k.a, k.b},
				Evidence: ag.evidence,
				Message:  "契约允许的近似重复段落：" + ag.reason,
			})
			continue
		}
		if ag.count == 0 {
			continue
		}
		findings = append(findings, domain.Finding{
			Rule:       "near_duplicate_paragraph",
			Severity:   domain.SeverityError,
			Chapters:   []int{k.a, k.b},
			Evidence:   ag.evidence,
			Message:    "跨章近似重复段落（" + itoa(ag.count) + " 处，最高相似度 " + formatScore(ag.score) + "）",
			RepairKind: domain.RepairCompress,
		})
	}
	return findings
}

// findDuplicateSentences 找出跨任意两章重复的句子（不再要求 stylestat 的 ≥3 章）。
func findDuplicateSentences(inputs []ChapterInput, contract *domain.BookContract, cfg Config) ([]domain.Finding, int) {
	sentChapters := make(map[string]map[int]struct{})
	sentRaw := make(map[string]string)
	for _, in := range inputs {
		for _, s := range splitSentences(in.Content) {
			norm := normalizeKeepAlnum(s)
			if len([]rune(norm)) < cfg.DupSentenceMinRunes {
				continue
			}
			set := sentChapters[norm]
			if set == nil {
				set = make(map[int]struct{})
				sentChapters[norm] = set
				sentRaw[norm] = s
			}
			set[in.Chapter] = struct{}{}
		}
	}
	matcher := newRepeatMatcher(contract)
	type item struct {
		norm     string
		chapters []int
		allowed  bool
		reason   string
	}
	var items []item
	norms := make([]string, 0, len(sentChapters))
	for norm := range sentChapters {
		norms = append(norms, norm)
	}
	sort.Strings(norms)
	for _, norm := range norms {
		set := sentChapters[norm]
		if len(set) < 2 {
			continue
		}
		chs := make([]int, 0, len(set))
		for ch := range set {
			chs = append(chs, ch)
		}
		sort.Ints(chs)
		allowed := true
		reason := ""
		for i := 0; i < len(chs) && allowed; i++ {
			for j := i + 1; j < len(chs); j++ {
				res := matcher.claim(chs[i], chs[j], sentRaw[norm])
				if !res.allowed {
					allowed = false
					break
				}
				reason = res.reason
			}
		}
		if allowed {
			items = append(items, item{norm: norm, chapters: chs, allowed: true, reason: reason})
		} else {
			items = append(items, item{norm: norm, chapters: chs})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if len(items[i].chapters) != len(items[j].chapters) {
			return len(items[i].chapters) > len(items[j].chapters)
		}
		if items[i].chapters[0] != items[j].chapters[0] {
			return items[i].chapters[0] < items[j].chapters[0]
		}
		return items[i].norm < items[j].norm
	})

	var findings []domain.Finding
	for _, it := range items {
		sev := domain.SeverityError
		msg := "跨章重复句子"
		repair := domain.RepairEdit
		if it.allowed {
			sev = domain.SeverityInfo
			msg = "契约允许的跨章重复句子：" + it.reason
			repair = ""
		}
		findings = append(findings, domain.Finding{
			Rule:       "duplicate_sentence",
			Severity:   sev,
			Chapters:   it.chapters,
			Evidence:   snippet(sentRaw[it.norm], 80),
			Message:    msg + "（出现于 " + itoa(len(it.chapters)) + " 章）",
			RepairKind: repair,
		})
	}
	return findings, len(items)
}

// chapterTitle 从正文首个非空行提取章标题。
func chapterTitle(content string) string {
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		return strings.TrimSpace(strings.TrimLeft(t, "#"))
	}
	return ""
}
