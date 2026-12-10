package store

import (
	"sort"

	"github.com/voocel/ainovel-cli/internal/aiflavor"
)

// aiFlavorLogPath 是 AI 味报告的追加日志。一行一份报告，按
// chapter + content hash 去重；重复扫描不会重复追加。
const aiFlavorLogPath = "meta/ai_flavor.jsonl"

// AIFlavorStore 管理确定性 AI 味报告（append-only 事实日志）。
//
// 定位：报告只是**事实**，供 writer 自检、Editor 参考与 TUI/diag 展示；
// 它不写 Progress、不参与 Route、不触发返工。因此这里不做任何"清理"操作——
// 删除历史报告会让趋势对比失去意义。
type AIFlavorStore struct {
	io  *IO
	log *appendLog[aiflavor.Report]
}

func NewAIFlavorStore(io *IO) *AIFlavorStore {
	return &AIFlavorStore{
		io: io,
		log: newAppendLog(
			aiFlavorLogPath,
			"meta/ai_flavor.json", // 不存在的历史格式，仅满足通用签名；命中时按数组迁移
			func(r aiflavor.Report) string { return r.ReportKey() },
			cloneAIFlavorReport,
		),
	}
}

// Append 落盘一组报告，返回实际新增的记录。同一章同一正文的重复扫描不计入新增。
func (s *AIFlavorStore) Append(reports ...aiflavor.Report) ([]aiflavor.Report, error) {
	if len(reports) == 0 {
		return nil, nil
	}
	s.io.mu.Lock()
	defer s.io.mu.Unlock()
	return s.log.appendUnlocked(s.io, reports)
}

// LoadAll 返回全部报告，按章号升序；同一章保留最新一条（文件顺序即写入顺序）。
func (s *AIFlavorStore) LoadAll() ([]aiflavor.Report, error) {
	s.io.mu.RLock()
	defer s.io.mu.RUnlock()
	all, err := s.log.allUnlocked(s.io)
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, nil
	}
	latest := make(map[int]aiflavor.Report, len(all))
	for _, report := range all {
		latest[report.Chapter] = report
	}
	out := make([]aiflavor.Report, 0, len(latest))
	for _, report := range latest {
		out = append(out, report)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Chapter < out[j].Chapter })
	return out, nil
}

// LoadChapter 返回某章最新一份报告；不存在时返回 nil（不是错误）。
func (s *AIFlavorStore) LoadChapter(chapter int) (*aiflavor.Report, error) {
	all, err := s.LoadAll()
	if err != nil {
		return nil, err
	}
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].Chapter == chapter {
			report := all[i]
			return &report, nil
		}
	}
	return nil, nil
}

// Recent 返回最近 n 章的报告（按章号升序），用于趋势展示。
func (s *AIFlavorStore) Recent(n int) ([]aiflavor.Report, error) {
	all, err := s.LoadAll()
	if err != nil {
		return nil, err
	}
	if n > 0 && len(all) > n {
		all = all[len(all)-n:]
	}
	return all, nil
}

// LoadHistory 返回某章按写入顺序排列的全部报告（不去重）。
// 用于 /deai 展示"打磨前 → 打磨后"：两次扫描正文不同，是两条独立记录。
func (s *AIFlavorStore) LoadHistory(chapter int) ([]aiflavor.Report, error) {
	s.io.mu.RLock()
	defer s.io.mu.RUnlock()
	all, err := s.log.allUnlocked(s.io)
	if err != nil {
		return nil, err
	}
	var out []aiflavor.Report
	for _, report := range all {
		if report.Chapter == chapter {
			out = append(out, report)
		}
	}
	return out, nil
}

func cloneAIFlavorReport(r aiflavor.Report) aiflavor.Report {
	if len(r.Dimensions) == 0 {
		return r
	}
	dims := make([]aiflavor.Dimension, len(r.Dimensions))
	for i, dim := range r.Dimensions {
		metrics := make([]aiflavor.Metric, len(dim.Metrics))
		copy(metrics, dim.Metrics)
		dim.Metrics = metrics
		dims[i] = dim
	}
	r.Dimensions = dims
	return r
}
