package aiflavor

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/voocel/ainovel-cli/internal/rules"
)

// normalChapters 构造一段"不像 AI"的基线：句长参差、对话长短不一、
// 少套句。用于验证当前章相对本书基线偏高/偏低。
func normalChapters() []string {
	return []string{
		"他把刀横在膝上，没说话。\n\n风从门缝钻进来，吹得灯苗一歪。\n\n“走？”她问。\n\n“不走。”\n\n他站起来，把刀收进鞘里，动作很慢。外面有人咳嗽，咳了两声就停了。",
		"天亮时雨小了。\n\n院子里积水没过脚背，他卷起裤腿，一脚踩下去，凉得很。\n\n“你昨晚又没睡。”\n\n“睡了两个时辰。”\n\n她没再追问，转身去灶下添柴。火烧起来，锅里的水慢慢响。",
		"集市比昨日冷清。\n\n卖饼的老头靠着摊子打盹，苍蝇在他脸上爬。\n\n“这么早收摊？”\n\n“卖完了。”\n\n老头睁开一只眼，又闭上。他站着看了一会儿，买了两个凉透的饼。",
		"官道上没什么人。\n\n马蹄声闷在土里，一下一下。\n\n“还有多远？”\n\n“三十里。”\n\n他不说话了。太阳偏西，影子被拉得很长，路边的草叶上全是灰。",
		"屋里有股药味。\n\n她坐在床边，手里拿着的帕子已经湿透。\n\n“大夫说熬过今晚就好。”\n\n“嗯。”\n\n他应了一声，眼睛一直看着窗外。窗外那棵树掉光了叶子，枝桠伸到瓦上。",
	}
}

// aiFlavoredText 集中放"AI 味"特征：三连排比、明喻轰炸、统一标签动词、
// 套句、矫正句、章首时间起手、章末短句收束。
const aiFlavoredText = `第二天清晨，他醒来时，心中不禁涌起一种说不出的感觉。
他深吸一口气，仿佛看到了过去，又仿佛是未来，如同一条长河，宛如一面镜子。
不是害怕，而是一种近乎虔诚的平静。
他看着远处，想着那些事，问着自己。
“你来了。”他说道。
“我来了。”他说道。
“我们要走了。”他说道。
“我们走吧。”他说道。
“好。”他说道。
他微微一笑，若有所思。
这一切的意义在于，真正的告别不是离开，而是遗忘。
他转过身，走向门外。
`

// TestAnalyze_BaselineInsufficient 基线不足 5 章时只出原始指标、不出分数。
func TestAnalyze_BaselineInsufficient(t *testing.T) {
	report := Analyze(Input{Chapter: 6, Text: aiFlavoredText, Baseline: normalChapters()[:4]})
	if report.Overall != -1 {
		t.Fatalf("基线不足时 Overall 应为 -1，得 %d", report.Overall)
	}
	if report.Baseline.Enough || report.Baseline.Min != minBaseline {
		t.Fatalf("Baseline 标记错误: %+v", report.Baseline)
	}
	for _, dim := range report.Dimensions {
		if dim.Score != -1 {
			t.Errorf("维度 %s 基线不足时不应出分，得 %d", dim.Key, dim.Score)
		}
		if len(dim.Metrics) == 0 {
			t.Errorf("维度 %s 至少要给出原始指标", dim.Key)
		}
	}
}

// TestAnalyze_FlavoredScoresHigher 是核心行为：同一基线、同一套指标，
// AI 味重的正文总分必须高于基线本身，且总分落在合法区间。
func TestAnalyze_FlavoredScoresHigher(t *testing.T) {
	base := normalChapters()
	report := Analyze(Input{Chapter: 6, Text: aiFlavoredText, Baseline: base})
	if report.Overall < 0 || report.Overall > 100 {
		t.Fatalf("Overall 越界: %d", report.Overall)
	}
	if report.Overall <= 55 {
		t.Fatalf("AI 味正文应显著高于基线中位 50，got %d", report.Overall)
	}

	// 对照：把基线中的一章当作"当前章"，它相对本书基线应当接近 50。
	neutral := Analyze(Input{Chapter: 6, Text: base[0], Baseline: base})
	if neutral.Overall < 0 {
		t.Fatalf("中性章应能出分，got %d", neutral.Overall)
	}
	if report.Overall <= neutral.Overall {
		t.Fatalf("AI 味正文(%d)应高于中性正文(%d)", report.Overall, neutral.Overall)
	}
}

// TestAnalyze_RepeatedSentenceDetected 逐字复读是跨章指标，必须对着基线算。
func TestAnalyze_RepeatedSentenceDetected(t *testing.T) {
	repeated := "他站在桥头，看着浑黄的河水一直往东流去。"
	base := []string{
		repeated,
		"他站在渡口，等了半个时辰也没见船来。",
		"雨点打在瓦上，声音很密，像是有人在屋顶上走动。",
		"她把灯芯拨亮了一点，房间里的影子跟着晃。",
		"他没有回头，脚步不快，一直走到巷子尽头。",
	}
	text := "夜里的风停了。\n\n" + repeated + "\n\n他摸了摸腰间的刀，沉默不语。"
	report := Analyze(Input{Chapter: 9, Text: text, Baseline: base})
	metric := findMetric(t, report, "repeated_sentence_ratio")
	if metric.Value <= 0 {
		t.Fatalf("应检出逐字复读句，得 %v", metric.Value)
	}
}

// TestAnalyze_RuleViolationsCount 规则违规计入词汇维度，复用 rules.Check 口径。
func TestAnalyze_RuleViolationsCount(t *testing.T) {
	ruleSet := rules.Structured{
		FatigueWords: map[string]int{"看着": 1},
	}
	text := "他看着窗外。\n\n他看着灯。\n\n他看着自己的手。"
	report := Analyze(Input{Chapter: 3, Text: text, Rules: ruleSet})
	metric := findMetric(t, report, "rule_violation_density")
	if metric.Value <= 0 {
		t.Fatalf("疲劳词超阈值应计入违规密度，得 %v", metric.Value)
	}
}

// TestAnalyze_Deterministic 同一输入必须产出逐字节相同的结果，
// jsonl 去重、A/B 对比与 /diag 趋势都依赖这点。
func TestAnalyze_Deterministic(t *testing.T) {
	in := Input{Chapter: 7, Text: aiFlavoredText, Baseline: normalChapters()}
	a, err := json.Marshal(Analyze(in))
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(Analyze(in))
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != string(b) {
		t.Fatalf("同一输入的报告不稳定:\n%s\n%s", a, b)
	}
	if !strings.Contains(string(a), `"version":"`+Version+`"`) {
		t.Fatalf("报告缺少版本标记: %s", a)
	}
}

// TestChapterKey_DedupesByHashAndChapter 锁定去重键语义：同章同文只留一条，
// 章号或正文任一不同即为新记录。
func TestChapterKey_DedupesByHashAndChapter(t *testing.T) {
	r1 := Analyze(Input{Chapter: 1, Text: "甲"})
	r2 := Analyze(Input{Chapter: 1, Text: "乙"})
	r3 := Analyze(Input{Chapter: 2, Text: "甲"})
	if r1.ReportKey() != Analyze(Input{Chapter: 1, Text: "甲"}).ReportKey() {
		t.Fatal("同章同文应共享 ReportKey")
	}
	if r1.ReportKey() == r2.ReportKey() {
		t.Fatal("正文不同不应共享 ReportKey")
	}
	if r1.ReportKey() == r3.ReportKey() {
		t.Fatal("章节不同不应共享 ReportKey")
	}
}

func findMetric(t *testing.T, report Report, key string) Metric {
	t.Helper()
	for _, dim := range report.Dimensions {
		for _, m := range dim.Metrics {
			if m.Key == key {
				return m
			}
		}
	}
	t.Fatalf("报告缺少指标 %q", key)
	return Metric{}
}

func TestAnalyze_WebnovelReadabilityMetrics(t *testing.T) {
	text := strings.Repeat("长", 60) + "。\n\n然后他走了。接着她伤心地说：“别走。”\n"
	report := Analyze(Input{Chapter: 1, Text: text})
	for _, key := range []string{"long_sentence_ratio", "sequential_connector_density", "emotion_tag_density"} {
		metric := findMetric(t, report, key)
		if metric.Value <= 0 {
			t.Errorf("metric %s should be > 0, got %v", key, metric.Value)
		}
	}
}
