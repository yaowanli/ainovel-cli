package bookcheck

import (
	"strings"
	"testing"
)

func TestCheckStyleWarnsWebnovelReadability(t *testing.T) {
	long := strings.Repeat("长", 55) + "。"
	chapters := make([]ChapterInput, 5)
	for i := range chapters {
		chapters[i] = ChapterInput{
			Chapter: i + 1,
			Title:   "风起",
			Content: long + "然后他回头。接着她伤心地说：“走吧。”\n",
		}
	}
	findings := checkStyle(chapters)
	rules := map[string]bool{}
	for _, f := range findings {
		rules[f.Rule] = true
	}
	if !rules["long_sentence_ratio"] {
		t.Fatalf("expected long_sentence_ratio warning, got %+v", findings)
	}

	for i := range chapters {
		chapters[i].Content = "清晨，他推开门。" + chapters[i].Content
	}
	findings = checkStyle(chapters)
	rules = map[string]bool{}
	for _, f := range findings {
		rules[f.Rule] = true
	}
	if !rules["opening_time_uniform"] {
		t.Fatalf("expected opening_time_uniform warning, got %+v", findings)
	}
}
