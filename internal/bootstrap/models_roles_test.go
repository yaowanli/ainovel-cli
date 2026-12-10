package bootstrap

import (
	"testing"
)

// newRoleTestModelSet 构造一个不需要网络的多角色 ModelSet：provider 指向本机
// 黑洞地址，只在真正发请求时才会失败。
func newRoleTestModelSet(t *testing.T, roles map[string]RoleConfig) *ModelSet {
	t.Helper()
	cfg := Config{
		Provider:  "stub",
		ModelName: "m-default",
		Providers: map[string]ProviderConfig{
			"stub": {Type: "openai", APIKey: "k", BaseURL: "http://127.0.0.1:1"},
		},
		Roles: roles,
	}
	ms, err := NewModelSet(cfg)
	if err != nil {
		t.Fatalf("NewModelSet: %v", err)
	}
	return ms
}

// TestModelSet_ResolvesInheritanceChain 锁定继承链语义：子角色未配置时沿 parent 上溯，
// 最终落到 default；显式配置优先于继承。
func TestModelSet_ResolvesInheritanceChain(t *testing.T) {
	ms := newRoleTestModelSet(t, map[string]RoleConfig{
		"architect": {Provider: "stub", Model: "m-arch"},
		"writer":    {Provider: "stub", Model: "m-writer"},
		"editor":    {Provider: "stub", Model: "m-editor"},
	})

	cases := []struct {
		role      string
		wantModel string
		explicit  bool
		inherited string
	}{
		{"architect_short", "m-arch", false, "architect"},
		{"architect_long", "m-arch", false, "architect"},
		{"simulate", "m-arch", false, "architect"},
		{"style_skills", "m-arch", false, "architect"},
		{"import_segment", "m-arch", false, "architect"},
		{"polisher", "m-writer", false, "writer"},
		{"revision", "m-editor", false, "editor"},
		{"arbiter", "m-default", false, "default"},
		{"cocreate", "m-default", false, "default"},
		{"rules_normalize", "m-default", false, "default"},
		{"era_proposal", "m-default", false, "default"},
		{"architect", "m-arch", true, ""},
		{"writer", "m-writer", true, ""},
		{"default", "m-default", true, ""},
	}
	for _, c := range cases {
		model, explicit := mustSelection(t, ms, c.role)
		if model != c.wantModel {
			t.Errorf("%s 生效模型 = %q, want %q", c.role, model, c.wantModel)
		}
		if explicit != c.explicit {
			t.Errorf("%s explicit = %v, want %v", c.role, explicit, c.explicit)
		}
		if got := ms.InheritedFrom(c.role); got != c.inherited {
			t.Errorf("%s InheritedFrom = %q, want %q", c.role, got, c.inherited)
		}
	}
}

// TestModelSet_SwapChildDoesNotLeakToParent 验证显式覆盖子角色不影响父角色，
// 且父角色切换后未显式配置的子角色自动跟随。
func TestModelSet_SwapChildDoesNotLeakToParent(t *testing.T) {
	ms := newRoleTestModelSet(t, map[string]RoleConfig{
		"writer": {Provider: "stub", Model: "m-writer"},
	})

	if err := ms.Swap("polisher", "stub", "m-polish"); err != nil {
		t.Fatalf("Swap(polisher): %v", err)
	}
	if model, explicit := mustSelection(t, ms, "polisher"); model != "m-polish" || !explicit {
		t.Fatalf("polisher = (%q, %v), want (m-polish, true)", model, explicit)
	}
	if model, _ := mustSelection(t, ms, "writer"); model != "m-writer" {
		t.Fatalf("父角色 writer 被污染为 %q", model)
	}

	// 父角色切换：已显式配置的 polisher 不受影响，未配置的 architect_short 跟随父角色。
	if err := ms.Swap("architect", "stub", "m-arch"); err != nil {
		t.Fatalf("Swap(architect): %v", err)
	}
	if model, _ := mustSelection(t, ms, "architect_short"); model != "m-arch" {
		t.Fatalf("architect_short 应跟随 architect，得 %q", model)
	}
	if model, _ := mustSelection(t, ms, "polisher"); model != "m-polish" {
		t.Fatalf("显式配置的 polisher 不应被 writer 影响，得 %q", model)
	}

	// 切父角色 writer 仍然不影响已显式配置的 polisher。
	if err := ms.Swap("writer", "stub", "m-writer2"); err != nil {
		t.Fatalf("Swap(writer): %v", err)
	}
	if model, _ := mustSelection(t, ms, "polisher"); model != "m-polish" {
		t.Fatalf("显式配置的 polisher 不应被 writer2 影响，得 %q", model)
	}
}

// TestModelSet_RoutingTableCoversAllKnownRoles 保证路由表与已知角色清单同源，
// 不会出现"面板看得到但解析不了"或反之。
func TestModelSet_RoutingTableCoversAllKnownRoles(t *testing.T) {
	ms := newRoleTestModelSet(t, nil)
	rows := ms.RoutingTable()
	if len(rows) != len(KnownRoles()) {
		t.Fatalf("RoutingTable 行数 = %d, want %d", len(rows), len(KnownRoles()))
	}
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		if seen[row.Role] {
			t.Fatalf("角色 %q 重复出现", row.Role)
		}
		seen[row.Role] = true
		if row.Provider != "stub" || row.Model != "m-default" {
			t.Errorf("%s 未配置时应落到 default，得 %s/%s", row.Role, row.Provider, row.Model)
		}
	}
}

func mustSelection(t *testing.T, ms *ModelSet, role string) (model string, explicit bool) {
	t.Helper()
	_, model, explicit = ms.CurrentSelection(role)
	return model, explicit
}
