package domain

import "testing"

// Scope.Key 的规范化必须与 Matches 逐条对齐，否则索引会漏命中或误命中。
// 这条不变量是 CheckpointStore 用 map 取代线性扫描的前提。
func TestScopeKeyMatchesSemantics(t *testing.T) {
	scopes := []Scope{
		ChapterScope(3),
		ArcScope(2, 1),
		VolumeScope(2),
		GlobalScope(),
		// 带无关字段的构造：Matches 认为它们与干净构造相同。
		{Kind: ScopeGlobal, Chapter: 9, Volume: 9, Arc: 9},
		{Kind: ScopeChapter, Chapter: 3, Volume: 7},
	}
	for _, a := range scopes {
		for _, b := range scopes {
			if got := a.Key() == b.Key(); got != a.Matches(b) {
				t.Errorf("Key 相等=%v 但 Matches=%v：%v vs %v", got, a.Matches(b), a, b)
			}
		}
	}
}
