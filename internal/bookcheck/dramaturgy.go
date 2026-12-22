package bookcheck

import (
	"fmt"
	"sort"
	"strings"

	"github.com/voocel/ainovel-cli/internal/domain"
)

// checkDramaturgy 是戏剧性审查的确定性基础层：只检查契约是否把“选择与代价”
// 说清楚、高潮章是否有明确的 owner 场景/beat。它只产出 warning，不替代
// BookCheck 的必过门禁；真正的语义评价由 Editor 的 dramaturgy review 完成。
func checkDramaturgy(contract *domain.BookContract, byChapter map[int]ChapterInput) []domain.Finding {
	if contract == nil {
		return nil
	}
	var findings []domain.Finding

	// 场景只要声明了任一戏剧性要素，就要求四个齐全（goal/obstacle/turn/stakes）；
	// 完全没声明的旧契约保持兼容，不告警。
	sceneIDs := make([]string, 0, len(contract.Scenes))
	sceneByID := make(map[string]domain.ContractScene, len(contract.Scenes))
	for _, sc := range contract.Scenes {
		sceneByID[sc.ID] = sc
		sceneIDs = append(sceneIDs, sc.ID)
	}
	sort.Strings(sceneIDs)
	for _, id := range sceneIDs {
		sc := sceneByID[id]
		declared := 0
		for _, v := range []string{sc.Goal, sc.Obstacle, sc.Turn, sc.Stakes} {
			if strings.TrimSpace(v) != "" {
				declared++
			}
		}
		if declared == 0 || declared == 4 {
			continue
		}
		var missing []string
		if strings.TrimSpace(sc.Goal) == "" {
			missing = append(missing, "goal")
		}
		if strings.TrimSpace(sc.Obstacle) == "" {
			missing = append(missing, "obstacle")
		}
		if strings.TrimSpace(sc.Turn) == "" {
			missing = append(missing, "turn")
		}
		if strings.TrimSpace(sc.Stakes) == "" {
			missing = append(missing, "stakes")
		}
		findings = append(findings, domain.Finding{
			Rule:     "dramaturgy_scene_incomplete",
			Severity: domain.SeverityWarning,
			Chapters: []int{sc.OwnerChapter},
			Evidence: fmt.Sprintf("scene=%s 缺少 %s", sc.ID, strings.Join(missing, "、")),
			Message:  "场景声明了部分戏剧性要素，但 goal/obstacle/turn/stakes 不完整",
		})
	}

	if contract.ClimaxChapter <= 0 {
		return findings
	}
	climax := contract.ClimaxChapter
	if strings.TrimSpace(contract.ClimaxChoice) == "" || strings.TrimSpace(contract.ClimaxCost) == "" {
		findings = append(findings, domain.Finding{
			Rule:     "dramaturgy_climax_unclear",
			Severity: domain.SeverityWarning,
			Chapters: []int{climax},
			Evidence: fmt.Sprintf("climax_chapter=%d choice=%q cost=%q", climax, contract.ClimaxChoice, contract.ClimaxCost),
			Message:  "高潮章未在契约中写明明确的选择（climax_choice）与代价（climax_cost）",
		})
	}
	if _, ok := byChapter[climax]; !ok {
		findings = append(findings, domain.Finding{
			Rule:     "dramaturgy_climax_missing",
			Severity: domain.SeverityWarning,
			Chapters: []int{climax},
			Evidence: fmt.Sprintf("climax_chapter=%d 尚未完成", climax),
			Message:  "契约标记的高潮章尚未完成",
		})
		return findings
	}
	hasOwner := false
	hasDrama := false
	for _, sc := range contract.Scenes {
		if sc.OwnerChapter != climax {
			continue
		}
		hasOwner = true
		if strings.TrimSpace(sc.Turn) != "" && strings.TrimSpace(sc.Stakes) != "" {
			hasDrama = true
		}
	}
	for _, b := range contract.Beats {
		if b.OwnerChapter == climax {
			hasOwner = true
			break
		}
	}
	if !hasOwner {
		findings = append(findings, domain.Finding{
			Rule:     "dramaturgy_climax_unowned",
			Severity: domain.SeverityWarning,
			Chapters: []int{climax},
			Evidence: fmt.Sprintf("climax_chapter=%d 没有 owner 场景或 beat", climax),
			Message:  "高潮章没有声明归属它的场景或关键情节",
		})
	} else if !hasDrama && contract.ClimaxChoice == "" {
		findings = append(findings, domain.Finding{
			Rule:     "dramaturgy_climax_flat",
			Severity: domain.SeverityWarning,
			Chapters: []int{climax},
			Evidence: fmt.Sprintf("climax_chapter=%d 的场景均缺少 turn+stakes", climax),
			Message:  "高潮章场景未声明转折与代价，可能缺少明确高潮",
		})
	}
	return findings
}
