package store

import (
	"os"

	"github.com/voocel/ainovel-cli/internal/domain"
)

const (
	contractPath     = "meta/contract.json"
	bookCheckPath    = "meta/bookcheck.json"
	bookCheckMDPath  = "meta/bookcheck.md"
	repairBriefsPath = "meta/repair_briefs.json"
	ledgerPath       = "meta/ledger.jsonl"
	dramaturgyPath   = "meta/dramaturgy.json"
	dramaturgyMDPath = "meta/dramaturgy.md"
)

// ContractStore 管理书级契约 meta/contract.json。
type ContractStore struct {
	io *IO
}

func NewContractStore(io *IO) *ContractStore { return &ContractStore{io: io} }

// Load 返回 nil（不存在）或已解析的 contract；损坏必须显式报错。
func (s *ContractStore) Load() (*domain.BookContract, error) {
	var c domain.BookContract
	if err := s.io.ReadJSON(contractPath, &c); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	return &c, nil
}

func (s *ContractStore) Save(c domain.BookContract) error {
	return s.io.WriteJSON(contractPath, c)
}

// BookCheckStore 管理最近一次书级检查报告。报告是派生事实，每次全量覆盖。
type BookCheckStore struct {
	io *IO
}

func NewBookCheckStore(io *IO) *BookCheckStore { return &BookCheckStore{io: io} }

func (s *BookCheckStore) Load() (*domain.BookCheckReport, error) {
	var r domain.BookCheckReport
	if err := s.io.ReadJSON(bookCheckPath, &r); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	return &r, nil
}

func (s *BookCheckStore) Save(r domain.BookCheckReport, markdown string) error {
	return s.io.WithWriteLock(func() error {
		if err := s.io.WriteJSONUnlocked(bookCheckPath, r); err != nil {
			return err
		}
		if markdown != "" {
			if err := s.io.WriteMarkdownUnlocked(bookCheckMDPath, markdown); err != nil {
				return err
			}
		}
		return nil
	})
}

// SaveDramaturgy 保存 Editor 的戏剧性报告（只作编辑层报告，不参与门禁）。
func (s *BookCheckStore) SaveDramaturgy(r domain.DramaturgyReview, markdown string) error {
	return s.io.WithWriteLock(func() error {
		if err := s.io.WriteJSONUnlocked(dramaturgyPath, r); err != nil {
			return err
		}
		if markdown != "" {
			if err := s.io.WriteMarkdownUnlocked(dramaturgyMDPath, markdown); err != nil {
				return err
			}
		}
		return nil
	})
}

// LoadDramaturgy 读取最近一次戏剧性报告；不存在返回 nil。
func (s *BookCheckStore) LoadDramaturgy() (*domain.DramaturgyReview, error) {
	var r domain.DramaturgyReview
	if err := s.io.ReadJSON(dramaturgyPath, &r); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	return &r, nil
}

// RepairBriefStore 管理按章挂载的结构化返工简报 meta/repair_briefs.json。
type RepairBriefStore struct {
	io *IO
}

func NewRepairBriefStore(io *IO) *RepairBriefStore { return &RepairBriefStore{io: io} }

func (s *RepairBriefStore) loadUnlocked() (map[int]domain.RepairBrief, error) {
	var briefs map[int]domain.RepairBrief
	if err := s.io.ReadJSONUnlocked(repairBriefsPath, &briefs); err != nil {
		if os.IsNotExist(err) {
			return map[int]domain.RepairBrief{}, nil
		}
		return nil, err
	}
	if briefs == nil {
		briefs = map[int]domain.RepairBrief{}
	}
	return briefs, nil
}

func (s *RepairBriefStore) LoadAll() (map[int]domain.RepairBrief, error) {
	return s.loadUnlocked()
}

func (s *RepairBriefStore) Load(chapter int) (*domain.RepairBrief, error) {
	briefs, err := s.loadUnlocked()
	if err != nil {
		return nil, err
	}
	brief, ok := briefs[chapter]
	if !ok {
		return nil, nil
	}
	return &brief, nil
}

// Put 写入一组章号的简报（同一 brief 的 Chapters 中每章都挂同一条）。
func (s *RepairBriefStore) Put(brief domain.RepairBrief) error {
	return s.io.WithWriteLock(func() error {
		briefs, err := s.loadUnlocked()
		if err != nil {
			return err
		}
		for _, ch := range brief.Chapters {
			if ch > 0 {
				briefs[ch] = brief
			}
		}
		return s.io.WriteJSONUnlocked(repairBriefsPath, briefs)
	})
}

// ClearAll 清空全部章节简报（完结、导出或重新开始验收时使用）。
func (s *RepairBriefStore) ClearAll() error {
	return s.io.WithWriteLock(func() error {
		return s.io.WriteJSONUnlocked(repairBriefsPath, map[int]domain.RepairBrief{})
	})
}

// Prune 只保留 keep 中列出的章节简报，清理已不在返工队列里的过期条目。
func (s *RepairBriefStore) Prune(keep []int) error {
	allowed := make(map[int]struct{}, len(keep))
	for _, ch := range keep {
		allowed[ch] = struct{}{}
	}
	return s.io.WithWriteLock(func() error {
		briefs, err := s.loadUnlocked()
		if err != nil {
			return err
		}
		changed := false
		for ch := range briefs {
			if _, ok := allowed[ch]; !ok {
				delete(briefs, ch)
				changed = true
			}
		}
		if !changed {
			return nil
		}
		return s.io.WriteJSONUnlocked(repairBriefsPath, briefs)
	})
}

// Clear 清除指定章节的简报。
func (s *RepairBriefStore) Clear(chapter int) error {
	return s.io.WithWriteLock(func() error {
		briefs, err := s.loadUnlocked()
		if err != nil {
			return err
		}
		if _, ok := briefs[chapter]; !ok {
			return nil
		}
		delete(briefs, chapter)
		return s.io.WriteJSONUnlocked(repairBriefsPath, briefs)
	})
}

// LedgerStore 管理类型化事实账本 meta/ledger.jsonl（append-only）。
type LedgerStore struct {
	io  *IO
	log *appendLog[domain.LedgerEntry]
}

func NewLedgerStore(io *IO) *LedgerStore {
	return &LedgerStore{
		io: io,
		log: newAppendLog(
			ledgerPath,
			"meta/ledger.json", // 不存在的历史格式；命中时按数组迁移
			func(e domain.LedgerEntry) string { return e.LedgerKey() },
			func(e domain.LedgerEntry) domain.LedgerEntry { return e },
		),
	}
}

func (s *LedgerStore) Append(entries ...domain.LedgerEntry) ([]domain.LedgerEntry, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	s.io.mu.Lock()
	defer s.io.mu.Unlock()
	return s.log.appendUnlocked(s.io, entries)
}

func (s *LedgerStore) LoadAll() ([]domain.LedgerEntry, error) {
	s.io.mu.RLock()
	defer s.io.mu.RUnlock()
	return s.log.allUnlocked(s.io)
}
