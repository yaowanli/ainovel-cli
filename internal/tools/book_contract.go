package tools

import (
	"fmt"
	"sort"
	"strings"

	"github.com/voocel/ainovel-cli/internal/domain"
	"github.com/voocel/ainovel-cli/internal/errs"
)

// validateContractClaims 是 plan_chapter 与 commit_chapter 共用的场景/情节所有权门禁。
// 规则：
//   - 契约存在时，所有权属于本章的 scene/beat 必须全部声明；
//   - 声明的 id 必须存在，且 owner_chapter == 本章；
//   - 同一列表内不得重复。
func validateContractClaims(contract *domain.BookContract, chapter int, sceneIDs, beatIDs []string, caller string) error {
	if contract == nil {
		return nil
	}
	sceneByID := make(map[string]domain.ContractScene, len(contract.Scenes))
	for _, s := range contract.Scenes {
		sceneByID[s.ID] = s
	}
	beatByID := make(map[string]domain.ContractBeat, len(contract.Beats))
	for _, b := range contract.Beats {
		beatByID[b.ID] = b
	}

	declaredScenes := make(map[string]struct{}, len(sceneIDs))
	for _, id := range sceneIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			return fmt.Errorf("%s: scene_ids 含空 id: %w", caller, errs.ErrToolArgs)
		}
		if _, dup := declaredScenes[id]; dup {
			return fmt.Errorf("%s: scene_ids 重复声明 %q: %w", caller, id, errs.ErrToolArgs)
		}
		declaredScenes[id] = struct{}{}
		scene, ok := sceneByID[id]
		if !ok {
			return fmt.Errorf("%s: scene id %q 未在 contract 中声明: %w", caller, id, errs.ErrToolPrecondition)
		}
		if scene.OwnerChapter != chapter {
			return fmt.Errorf("%s: scene %q 的 owner 是第 %d 章，第 %d 章不能声明（同类场景只能由 owner 完整戏剧化）: %w",
				caller, id, scene.OwnerChapter, chapter, errs.ErrToolPrecondition)
		}
	}
	declaredBeats := make(map[string]struct{}, len(beatIDs))
	for _, id := range beatIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			return fmt.Errorf("%s: beat_ids 含空 id: %w", caller, errs.ErrToolArgs)
		}
		if _, dup := declaredBeats[id]; dup {
			return fmt.Errorf("%s: beat_ids 重复声明 %q: %w", caller, id, errs.ErrToolArgs)
		}
		declaredBeats[id] = struct{}{}
		beat, ok := beatByID[id]
		if !ok {
			return fmt.Errorf("%s: beat id %q 未在 contract 中声明: %w", caller, id, errs.ErrToolPrecondition)
		}
		if beat.OwnerChapter != chapter {
			return fmt.Errorf("%s: beat %q 的 owner 是第 %d 章，第 %d 章不能声明: %w",
				caller, id, beat.OwnerChapter, chapter, errs.ErrToolPrecondition)
		}
	}

	var missingScenes, missingBeats []string
	for _, s := range contract.Scenes {
		if s.OwnerChapter == chapter {
			if _, ok := declaredScenes[s.ID]; !ok {
				missingScenes = append(missingScenes, s.ID)
			}
		}
	}
	for _, b := range contract.Beats {
		if b.OwnerChapter == chapter {
			if _, ok := declaredBeats[b.ID]; !ok {
				missingBeats = append(missingBeats, b.ID)
			}
		}
	}
	sort.Strings(missingScenes)
	sort.Strings(missingBeats)
	if len(missingScenes) > 0 || len(missingBeats) > 0 {
		var parts []string
		if len(missingScenes) > 0 {
			parts = append(parts, "scene_ids 缺少 "+strings.Join(missingScenes, ","))
		}
		if len(missingBeats) > 0 {
			parts = append(parts, "beat_ids 缺少 "+strings.Join(missingBeats, ","))
		}
		return fmt.Errorf("%s: 第 %d 章必须声明自己拥有的全部契约项：%s: %w",
			caller, chapter, strings.Join(parts, "；"), errs.ErrToolPrecondition)
	}
	return nil
}
