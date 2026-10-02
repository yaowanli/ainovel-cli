package store

import (
	"fmt"

	"github.com/voocel/ainovel-cli/internal/domain"
)

// BuildCast 从接纳记录构建当前配角视图。
//
// 只取 CastSource 而非完整 ChapterRecord：投影用不到正文，而正文是记录里最大的字段。
func (s *Store) BuildCast(chapters []int) ([]domain.CastEntry, error) {
	sources, err := s.ChapterRecords.LoadCastSources(chapters)
	if err != nil {
		return nil, fmt.Errorf("读取章节记录: %w", err)
	}
	characters, err := s.Characters.Load()
	if err != nil {
		return nil, fmt.Errorf("读取核心角色: %w", err)
	}
	return domain.ProjectCast(sources, characters), nil
}
