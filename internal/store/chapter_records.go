package store

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/voocel/ainovel-cli/internal/domain"
)

const chapterRecordsDir = "meta/chapter_records"

// ErrChapterRecordDigestMismatch 表示接纳记录里保存的正文摘要与 content 字段不一致，
// 通常是记录被外部改写或旧版本写入留下了损坏记录。
var ErrChapterRecordDigestMismatch = errors.New("content digest mismatch")

type ChapterRecordStore struct {
	io *IO

	// castCache 缓存 CastSource 投影（不含正文）。BuildCast 每章都要重算全部已完成章，
	// 而 ChapterRecord 带完整正文，长篇下等于每次 novel_context 都重读全库正文。
	// 缓存以文件指纹（mtime+size）失效，改记录后自然失效，无需显式清理。
	castMu    sync.Mutex
	castCache map[int]castCacheEntry
}

type castCacheEntry struct {
	stamp  Stamp
	source domain.CastSource
}

func NewChapterRecordStore(io *IO) *ChapterRecordStore {
	return &ChapterRecordStore{io: io, castCache: make(map[int]castCacheEntry)}
}

func ChapterRecordPath(chapter int) string {
	return fmt.Sprintf("%s/%06d.json", chapterRecordsDir, chapter)
}

func (s *ChapterRecordStore) Load(chapter int) (*domain.ChapterRecord, error) {
	var record domain.ChapterRecord
	if err := s.io.ReadJSON(ChapterRecordPath(chapter), &record); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if err := validateChapterRecord(record); err != nil {
		return nil, fmt.Errorf("读取第 %d 章接纳记录: %w", chapter, err)
	}
	if record.Chapter != chapter {
		return nil, fmt.Errorf("读取第 %d 章接纳记录: 记录章节号为 %d", chapter, record.Chapter)
	}
	return &record, nil
}

func (s *ChapterRecordStore) Save(record domain.ChapterRecord) error {
	if err := validateChapterRecord(record); err != nil {
		return err
	}
	// 主动失效，不依赖 mtime 分辨率：同一时间片内改写且字节数不变时指纹可能撞车。
	s.invalidateCastSource(record.Chapter)
	return s.io.WriteJSON(ChapterRecordPath(record.Chapter), record)
}

func (s *ChapterRecordStore) invalidateCastSource(chapter int) {
	s.castMu.Lock()
	delete(s.castCache, chapter)
	s.castMu.Unlock()
}

// Prepare 构造下一版章节记录但不落盘，供跨记录不变量在写入前完成校验。
func (s *ChapterRecordStore) Prepare(chapter int, origin domain.ChapterOrigin, content string, facts domain.ChapterFacts, style domain.StyleDelta) (*domain.ChapterRecord, error) {
	existing, err := s.Load(chapter)
	if err != nil {
		return nil, err
	}
	record, _ := prepareChapterRecord(existing, chapter, origin, content, facts, style)
	return record, nil
}

func (s *ChapterRecordStore) Accept(chapter int, origin domain.ChapterOrigin, content string, facts domain.ChapterFacts, style domain.StyleDelta) (*domain.ChapterRecord, error) {
	existing, err := s.Load(chapter)
	if err != nil {
		return nil, err
	}
	record, changed := prepareChapterRecord(existing, chapter, origin, content, facts, style)
	if !changed {
		return record, nil
	}
	if err := s.Save(*record); err != nil {
		return nil, err
	}
	return record, nil
}

func prepareChapterRecord(existing *domain.ChapterRecord, chapter int, origin domain.ChapterOrigin, content string, facts domain.ChapterFacts, style domain.StyleDelta) (*domain.ChapterRecord, bool) {
	digest := domain.ChapterContentSHA256(content)
	revision := 1
	if existing != nil {
		// 覆盖旧记录时保住本章自己种下的伏笔：重写只换正文，不该抹掉这一章的埋设事实。
		facts.ForeshadowUpdates = domain.RestoreOwnPlants(existing.Facts.ForeshadowUpdates, facts.ForeshadowUpdates)
		if existing.ContentSHA256 == digest && existing.Origin == origin && reflect.DeepEqual(existing.Facts, facts) && reflect.DeepEqual(existing.StyleDelta, style) {
			return existing, false
		}
		revision = existing.Revision + 1
	}
	record := domain.ChapterRecord{
		Version:       domain.ChapterRecordVersion,
		Chapter:       chapter,
		Revision:      revision,
		Origin:        origin,
		Content:       domain.NormalizeChapterContent(content),
		ContentSHA256: digest,
		Facts:         facts,
		StyleDelta:    style,
		AcceptedAt:    time.Now(),
	}
	return &record, true
}

func (s *ChapterRecordStore) LoadCompleted(chapters []int) ([]domain.ChapterRecord, error) {
	numbers := slices.Clone(chapters)
	slices.Sort(numbers)
	records := make([]domain.ChapterRecord, 0, len(numbers))
	for _, chapter := range numbers {
		record, err := s.Load(chapter)
		if err != nil {
			return nil, err
		}
		if record == nil {
			return nil, fmt.Errorf("第 %d 章缺少接纳记录", chapter)
		}
		records = append(records, *record)
	}
	return records, nil
}

// LoadCastSources 批量取配角投影所需的最小切片，不携带正文。
//
// 与 LoadCompleted 的差别只有两点：返回值是 CastSource（不含 Content/StyleDelta），
// 且带 mtime+size 指纹的进程内缓存——调用方每章都算一次全部已完成章的投影，
// 没有缓存时 500 章规模每次要重读约 200 万 runes 正文。
func (s *ChapterRecordStore) LoadCastSources(chapters []int) ([]domain.CastSource, error) {
	numbers := slices.Clone(chapters)
	slices.Sort(numbers)
	sources := make([]domain.CastSource, 0, len(numbers))
	for _, chapter := range numbers {
		source, err := s.castSource(chapter)
		if err != nil {
			return nil, err
		}
		sources = append(sources, source)
	}
	return sources, nil
}

func (s *ChapterRecordStore) castSource(chapter int) (domain.CastSource, error) {
	rel := ChapterRecordPath(chapter)
	stamp := s.io.Stat(rel)

	s.castMu.Lock()
	entry, cached := s.castCache[chapter]
	s.castMu.Unlock()
	if cached && entry.stamp == stamp {
		return entry.source, nil
	}

	record, err := s.Load(chapter)
	if err != nil {
		return domain.CastSource{}, err
	}
	if record == nil {
		return domain.CastSource{}, fmt.Errorf("第 %d 章缺少接纳记录", chapter)
	}

	source := domain.NewCastSource(*record)
	s.castMu.Lock()
	s.castCache[chapter] = castCacheEntry{stamp: stamp, source: source}
	s.castMu.Unlock()
	return source, nil
}

func validateChapterRecord(record domain.ChapterRecord) error {
	switch {
	case record.Version != domain.ChapterRecordVersion:
		return fmt.Errorf("unsupported chapter record version %d", record.Version)
	case record.Chapter <= 0:
		return fmt.Errorf("chapter must be > 0")
	case record.Revision <= 0:
		return fmt.Errorf("revision must be > 0")
	case record.Origin != domain.ChapterOriginGenerated && record.Origin != domain.ChapterOriginUser && record.Origin != domain.ChapterOriginLegacy:
		return fmt.Errorf("invalid chapter origin %q", record.Origin)
	case record.ContentSHA256 != domain.ChapterContentSHA256(record.Content):
		return fmt.Errorf("%w", ErrChapterRecordDigestMismatch)
	case record.AcceptedAt.IsZero():
		return fmt.Errorf("accepted_at is required")
	}
	return nil
}
