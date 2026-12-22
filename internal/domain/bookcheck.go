package domain

import (
	"fmt"
	"regexp"
	"strings"
)

// BookContractVersion 是书级契约的当前 schema 版本。
const BookContractVersion = 1

// Severity 是 BookCheck finding 的严重度。只有 critical/error 会阻塞交付。
type Severity string

const (
	SeverityInfo     Severity = "info"
	SeverityWarning  Severity = "warning"
	SeverityError    Severity = "error"
	SeverityCritical Severity = "critical"
)

// Blocks 表示该严重度是否阻止提交/完结/导出。
func (s Severity) Blocks() bool { return s == SeverityCritical || s == SeverityError }

// RepairKind 是 finding 对应的修复动作粒度。它是给修复规划器的建议事实，
// 不是要求 BookCheck 自己执行修复。
type RepairKind string

const (
	RepairEdit          RepairKind = "edit"
	RepairCompress      RepairKind = "compress"
	RepairMerge         RepairKind = "merge"
	RepairSplit         RepairKind = "split"
	RepairReassignScene RepairKind = "reassign_scene"
	RepairRewrite       RepairKind = "rewrite"
	RepairFactFix       RepairKind = "fact_fix"
	RepairOutlineChange RepairKind = "outline_change"
)

// SceneMode 描述章节对一场戏的使用方式。
type SceneMode string

const (
	// SceneModeFull 由 owner 章节完整戏剧化。
	SceneModeFull SceneMode = "full"
	// SceneModeColdOpen 只允许呈现该场景的片段/结果，不得完整重演。
	SceneModeColdOpen SceneMode = "cold_open"
	// SceneModeReference 只允许提及、回指，不得展开成场景。
	SceneModeReference SceneMode = "reference"
)

// ValidSceneMode 返回场景模式是否合法（空值按 full 处理）。
func ValidSceneMode(mode SceneMode) bool {
	return mode == "" || mode == SceneModeFull || mode == SceneModeColdOpen || mode == SceneModeReference
}

// BookContract 是用户要求的结构化事实源：关键情节、场景所有权、结局元素、
// 硬事实与禁忌。它由 Architect 在规划期落盘，BookCheck 只读它。
type BookContract struct {
	Version       int              `json:"version"`
	TotalChapters int              `json:"total_chapters"`
	WordRange     [2]int           `json:"word_range,omitempty"` // 单章 [min,max]；0 表示不检查
	Structure     string           `json:"structure,omitempty"`  // 如“倒叙+插叙”
	Beats         []ContractBeat   `json:"beats"`
	Scenes        []ContractScene  `json:"scenes,omitempty"`
	Endings       []ContractEnding `json:"endings,omitempty"`
	HardFacts     []HardFact       `json:"hard_facts,omitempty"`
	Forbidden     []string         `json:"forbidden,omitempty"`
	AllowRepeats  []RepeatAllow    `json:"allow_repeats,omitempty"`
	// AllowedLatinTerms 是本书允许出现的拉丁字母术语（缩写/品牌/代码标识符）。
	// 命中这些词的 non_cjk_fragments 不再告警，避免技术/职场题材被合法缩写淹没。
	AllowedLatinTerms []string `json:"allowed_latin_terms,omitempty"`
	// ClimaxChapter 是全书高潮章号；ClimaxChoice/ClimaxCost 描述高潮章的明确选择与代价。
	ClimaxChapter int    `json:"climax_chapter,omitempty"`
	ClimaxChoice  string `json:"climax_choice,omitempty"`
	ClimaxCost    string `json:"climax_cost,omitempty"`
}

// ContractBeat 是一章必须兑现的关键情节。
type ContractBeat struct {
	ID           string   `json:"id"`
	Text         string   `json:"text"`
	OwnerChapter int      `json:"owner_chapter"`
	Keywords     []string `json:"keywords,omitempty"`
}

// ContractScene 是一场戏的唯一所有权声明。同一场戏只能有一个 full owner；
// 其他章节只能以 cold_open/reference 引用。
type ContractScene struct {
	ID           string    `json:"id"`
	BeatID       string    `json:"beat_id,omitempty"`
	OwnerChapter int       `json:"owner_chapter"`
	Time         string    `json:"time,omitempty"`
	Place        string    `json:"place,omitempty"`
	POV          string    `json:"pov,omitempty"`
	Summary      string    `json:"summary"`
	Mode         SceneMode `json:"mode,omitempty"`
	// 戏剧性要素（可选）：目标 / 阻碍 / 转折 / 代价。用于编辑层 dramaturgy review。
	Goal     string `json:"goal,omitempty"`
	Obstacle string `json:"obstacle,omitempty"`
	Turn     string `json:"turn,omitempty"`
	Stakes   string `json:"stakes,omitempty"`
}

// EffectiveMode 返回规范化后的场景模式。
func (s ContractScene) EffectiveMode() SceneMode {
	if s.Mode == "" {
		return SceneModeFull
	}
	return s.Mode
}

// ContractEnding 是结局必须出现的元素。
type ContractEnding struct {
	ID       string   `json:"id"`
	Text     string   `json:"text"`
	Keywords []string `json:"keywords"`
	Chapters []int    `json:"chapters,omitempty"`
}

// HardFact 是全书必须一致的权威事实值（金额、年龄、日期等）。
type HardFact struct {
	Entity    string `json:"entity"`
	Field     string `json:"field"`
	Value     string `json:"value"`
	Unit      string `json:"unit,omitempty"`
	AtChapter int    `json:"at_chapter,omitempty"`
	Note      string `json:"note,omitempty"`
}

// RepeatAllow 声明一处有意的跨章重复。必须写原因，避免 allowlist 变成垃圾桶。
type RepeatAllow struct {
	Chapters []int  `json:"chapters"`
	Text     string `json:"text,omitempty"`
	// Exact=true 时要求规范化后完全相等；否则只允许重复文本包含 Text（短语级）。
	Exact bool `json:"exact,omitempty"`
	// Pattern 是正则表达式白名单（对原文片段匹配），与 Text 二选一或并用。
	Pattern string `json:"pattern,omitempty"`
	// MaxOccurrences 限制同一对章最多允许的重复次数；0 表示不限制（仍应写清楚 reason）。
	MaxOccurrences int    `json:"max_occurrences,omitempty"`
	Reason         string `json:"reason"`
}

// BookContractKey 是 contract 的稳定身份（用于指纹与日志）。
func (c *BookContract) Validate(outlineChapters int) error {
	if c == nil {
		return fmt.Errorf("contract is nil")
	}
	if c.TotalChapters > 0 && outlineChapters > 0 && c.TotalChapters != outlineChapters {
		return fmt.Errorf("contract.total_chapters=%d 与大纲章数 %d 不一致", c.TotalChapters, outlineChapters)
	}
	if c.WordRange[0] < 0 || c.WordRange[1] < 0 {
		return fmt.Errorf("word_range 不能为负")
	}
	if c.WordRange[1] > 0 && c.WordRange[0] > c.WordRange[1] {
		return fmt.Errorf("word_range 下限 %d 大于上限 %d", c.WordRange[0], c.WordRange[1])
	}
	beatIDs := make(map[string]struct{}, len(c.Beats))
	for i, beat := range c.Beats {
		if strings.TrimSpace(beat.ID) == "" {
			return fmt.Errorf("beats[%d].id 为空", i)
		}
		if _, ok := beatIDs[beat.ID]; ok {
			return fmt.Errorf("beats 存在重复 id %q", beat.ID)
		}
		beatIDs[beat.ID] = struct{}{}
		if strings.TrimSpace(beat.Text) == "" {
			return fmt.Errorf("beats[%d].text 为空", i)
		}
		if beat.OwnerChapter <= 0 {
			return fmt.Errorf("beats[%d].owner_chapter 必须 > 0", i)
		}
		if outlineChapters > 0 && beat.OwnerChapter > outlineChapters {
			return fmt.Errorf("beats[%d].owner_chapter=%d 超出大纲章数 %d", i, beat.OwnerChapter, outlineChapters)
		}
	}
	sceneIDs := make(map[string]struct{}, len(c.Scenes))
	hasFullScene := false
	for i, scene := range c.Scenes {
		if strings.TrimSpace(scene.ID) == "" {
			return fmt.Errorf("scenes[%d].id 为空", i)
		}
		if _, ok := sceneIDs[scene.ID]; ok {
			return fmt.Errorf("scenes 存在重复 id %q", scene.ID)
		}
		sceneIDs[scene.ID] = struct{}{}
		if strings.TrimSpace(scene.Summary) == "" {
			return fmt.Errorf("scenes[%d].summary 为空", i)
		}
		if scene.OwnerChapter <= 0 {
			return fmt.Errorf("scenes[%d].owner_chapter 必须 > 0", i)
		}
		if outlineChapters > 0 && scene.OwnerChapter > outlineChapters {
			return fmt.Errorf("scenes[%d].owner_chapter=%d 超出大纲章数 %d", i, scene.OwnerChapter, outlineChapters)
		}
		if !ValidSceneMode(scene.Mode) {
			return fmt.Errorf("scenes[%d].mode=%q 非法（只能是 full/cold_open/reference）", i, scene.Mode)
		}
		if scene.EffectiveMode() == SceneModeFull {
			hasFullScene = true
		}
		if scene.BeatID != "" {
			if _, ok := beatIDs[scene.BeatID]; !ok {
				return fmt.Errorf("scenes[%d].beat_id=%q 未在 beats 中声明", i, scene.BeatID)
			}
		}
	}
	if len(c.Scenes) > 0 && !hasFullScene {
		return fmt.Errorf("scenes 至少需要一个 mode=full 的正本场景")
	}
	for i, ending := range c.Endings {
		if strings.TrimSpace(ending.ID) == "" {
			return fmt.Errorf("endings[%d].id 为空", i)
		}
		if strings.TrimSpace(ending.Text) == "" {
			return fmt.Errorf("endings[%d].text 为空", i)
		}
		hasKeyword := false
		for _, kw := range ending.Keywords {
			if strings.TrimSpace(kw) != "" {
				hasKeyword = true
				break
			}
		}
		if !hasKeyword {
			return fmt.Errorf("endings[%d] 至少需要一个非空 keyword", i)
		}
	}
	for i, fact := range c.HardFacts {
		if strings.TrimSpace(fact.Entity) == "" || strings.TrimSpace(fact.Field) == "" || strings.TrimSpace(fact.Value) == "" {
			return fmt.Errorf("hard_facts[%d] 需要 entity/field/value", i)
		}
	}
	for i, allow := range c.AllowRepeats {
		if len(allow.Chapters) < 2 {
			return fmt.Errorf("allow_repeats[%d] 至少需要两个章号", i)
		}
		if strings.TrimSpace(allow.Reason) == "" {
			return fmt.Errorf("allow_repeats[%d] 必须写 reason", i)
		}
		if strings.TrimSpace(allow.Text) == "" && strings.TrimSpace(allow.Pattern) == "" {
			return fmt.Errorf("allow_repeats[%d] 必须写 text 或 pattern（禁止仅凭章号放行全部重复）", i)
		}
		if allow.MaxOccurrences < 0 {
			return fmt.Errorf("allow_repeats[%d].max_occurrences 不能为负", i)
		}
		if strings.TrimSpace(allow.Pattern) != "" {
			if _, err := regexp.Compile(allow.Pattern); err != nil {
				return fmt.Errorf("allow_repeats[%d].pattern 非法：%v", i, err)
			}
		}
	}
	if c.ClimaxChapter < 0 {
		return fmt.Errorf("climax_chapter 不能为负")
	}
	if c.ClimaxChapter > 0 && outlineChapters > 0 && c.ClimaxChapter > outlineChapters {
		return fmt.Errorf("climax_chapter=%d 超出大纲章数 %d", c.ClimaxChapter, outlineChapters)
	}
	return nil
}

// BeatsByOwner 返回按 owner 分组的 beat。
func (c *BookContract) BeatsByOwner() map[int][]ContractBeat {
	out := make(map[int][]ContractBeat)
	if c == nil {
		return out
	}
	for _, beat := range c.Beats {
		out[beat.OwnerChapter] = append(out[beat.OwnerChapter], beat)
	}
	return out
}

// ScenesByOwner 返回按 owner 分组的 scene。
func (c *BookContract) ScenesByOwner() map[int][]ContractScene {
	out := make(map[int][]ContractScene)
	if c == nil {
		return out
	}
	for _, scene := range c.Scenes {
		out[scene.OwnerChapter] = append(out[scene.OwnerChapter], scene)
	}
	return out
}

// Finding 是一条书级检查结果。
type Finding struct {
	Rule       string     `json:"rule"`
	Severity   Severity   `json:"severity"`
	Chapters   []int      `json:"chapters,omitempty"`
	Evidence   string     `json:"evidence,omitempty"`
	Message    string     `json:"message"`
	RepairKind RepairKind `json:"repair_kind,omitempty"`
	AutoFix    bool       `json:"auto_fix,omitempty"`
}

// Blocking 表示该 finding 是否阻止完结/导出。
func (f Finding) Blocking() bool { return f.Severity.Blocks() }

// BookCheckStats 是报告里的确定性统计，供诊断与回归对比。
type BookCheckStats struct {
	Chapters        int `json:"chapters"`
	Paragraphs      int `json:"paragraphs"`
	Sentences       int `json:"sentences"`
	DuplicateBlocks int `json:"duplicate_blocks"`
	DuplicateSents  int `json:"duplicate_sentences"`
	ASCIIQuotes     int `json:"ascii_quotes"`
	UnbalancedQuote int `json:"unbalanced_quotes"`
}

// BookCheckReport 是 BookCheck 的一次完整输出，落盘 meta/bookcheck.json。
type BookCheckReport struct {
	GeneratedAt string         `json:"generated_at"`
	Chapters    int            `json:"chapters"`
	Contract    bool           `json:"contract"`
	Findings    []Finding      `json:"findings"`
	Stats       BookCheckStats `json:"stats"`
	Notes       []string       `json:"notes,omitempty"`
}

// BlockingFindings 返回所有阻塞项。
func (r *BookCheckReport) BlockingFindings() []Finding {
	if r == nil {
		return nil
	}
	var out []Finding
	for _, f := range r.Findings {
		if f.Blocking() {
			out = append(out, f)
		}
	}
	return out
}

// RepairBrief 是给 Writer 的结构化返工简报，按章挂载。
type RepairBrief struct {
	ID          string         `json:"id"`
	Kind        RepairKind     `json:"kind"`
	Chapters    []int          `json:"chapters"`
	TargetWords int            `json:"target_words,omitempty"`
	Keep        []string       `json:"keep,omitempty"`
	Remove      []string       `json:"remove,omitempty"`
	Reason      string         `json:"reason"`
	Findings    []string       `json:"findings,omitempty"`
	Details     []RepairDetail `json:"details,omitempty"`
	CreatedAt   string         `json:"created_at"`
}

// RepairDetail 是一条可执行的返工证据：重复句原文、对端章号、建议修改章节。
type RepairDetail struct {
	Rule          string `json:"rule"`
	Evidence      string `json:"evidence,omitempty"`
	OtherChapters []int  `json:"other_chapters,omitempty"`
	Suggested     string `json:"suggested,omitempty"`
	Message       string `json:"message,omitempty"`
}

// LedgerEntry 是类型化事实账本的一行，由 state_changes 确定性投影而来。
type LedgerEntry struct {
	Chapter int     `json:"chapter"`
	Entity  string  `json:"entity"`
	Field   string  `json:"field"`
	Raw     string  `json:"raw"`
	Kind    string  `json:"kind"` // money / age / date / count / text
	Numeric float64 `json:"numeric,omitempty"`
	Unit    string  `json:"unit,omitempty"`
	Reason  string  `json:"reason,omitempty"`
}

// LedgerKey 是 append-only 去重键。
func (e LedgerEntry) LedgerKey() string {
	return fmt.Sprintf("%d|%s|%s|%s|%s", e.Chapter, e.Entity, e.Field, e.Raw, e.Kind)
}

// DramaturgyReview 是 Editor 在全局审阅阶段产出的戏剧性报告。
// 它只用于编辑判断与回归对比，不参与提交/完结阻断。
type DramaturgyReview struct {
	Scope      string                   `json:"scope"` // global / arc
	Chapter    int                      `json:"chapter,omitempty"`
	Verdict    string                   `json:"verdict"` // pass / warning / fail
	Summary    string                   `json:"summary"`
	Scenes     []DramaturgySceneReview  `json:"scenes,omitempty"`
	Climax     *DramaturgyClimaxReview  `json:"climax,omitempty"`
	ReviewedAt string                   `json:"reviewed_at,omitempty"`
}

// DramaturgySceneReview 是对单个契约场景的戏剧性评价。
type DramaturgySceneReview struct {
	SceneID    string `json:"scene_id"`
	Verdict    string `json:"verdict"` // pass / warning / fail
	Evidence   string `json:"evidence"`
	Suggestion string `json:"suggestion,omitempty"`
}

// DramaturgyClimaxReview 检查高潮章是否有明确的选择与代价。
type DramaturgyClimaxReview struct {
	Chapter       int    `json:"chapter"`
	ChoicePresent bool   `json:"choice_present"`
	CostPresent   bool   `json:"cost_present"`
	Verdict       string `json:"verdict"`
	Evidence      string `json:"evidence"`
	Suggestion    string `json:"suggestion,omitempty"`
}
