package bookcheck

// Config 集中所有书级检查阈值。默认值面向中文长篇小说；测试可覆盖。
type Config struct {
	// DupBlockMinRunes 段落级逐字重复的最小规范化字数。
	DupBlockMinRunes int
	// DupSentenceMinRunes 句子级重复的最小规范化字数。
	DupSentenceMinRunes int
	// NearDupMinRunes 段落近似重复的最小规范化字数。
	NearDupMinRunes int
	// NearDupJaccard 近似重复的 8-gram Jaccard 阈值。
	NearDupJaccard float64
	// MaxNonFullWords 只拥有 cold_open/reference 场景的章节字数上限。
	MaxNonFullWords int
	// SkipCrossChapterDuplicates 在单章增量检查（commit 期）跳过跨章重复，
	// 把这些需要整书视角的检查统一延迟到完结/验收阶段一次批量扫描。
	SkipCrossChapterDuplicates bool
}

// DefaultConfig 返回产品默认阈值。
func DefaultConfig() Config {
	return Config{
		DupBlockMinRunes:    40,
		DupSentenceMinRunes: 12,
		NearDupMinRunes:     80,
		NearDupJaccard:      0.8,
		MaxNonFullWords:     1500,
	}
}

// Normalize 用默认值补齐未配置字段，保证零值 Config 也安全可用。
func (c Config) Normalize() Config {
	d := DefaultConfig()
	if c.DupBlockMinRunes <= 0 {
		c.DupBlockMinRunes = d.DupBlockMinRunes
	}
	if c.DupSentenceMinRunes <= 0 {
		c.DupSentenceMinRunes = d.DupSentenceMinRunes
	}
	if c.NearDupMinRunes <= 0 {
		c.NearDupMinRunes = d.NearDupMinRunes
	}
	if c.NearDupJaccard <= 0 || c.NearDupJaccard > 1 {
		c.NearDupJaccard = d.NearDupJaccard
	}
	if c.MaxNonFullWords <= 0 {
		c.MaxNonFullWords = d.MaxNonFullWords
	}
	return c
}
