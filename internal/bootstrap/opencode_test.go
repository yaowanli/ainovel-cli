package bootstrap

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/voocel/agentcore"
)

func TestProviderPresetsIncludeOpenCode(t *testing.T) {
	want := map[string]string{
		"opencode-go": "https://opencode.ai/inference/go/openai/v1",
		"opencode":    "https://opencode.ai/inference/openai/v1",
	}
	for _, preset := range ProviderPresets() {
		if base, ok := want[preset.Name]; ok {
			if preset.BaseURL != base {
				t.Errorf("preset %s base_url = %q, want %q", preset.Name, preset.BaseURL, base)
			}
			delete(want, preset.Name)
		}
	}
	for name := range want {
		t.Errorf("ProviderPresets missing %s", name)
	}
}

func TestOpenCodeProviderResolutionAndAPIKeyPolicy(t *testing.T) {
	pc := ProviderConfig{APIKey: "oc_sk_test"}
	for _, name := range []string{"opencode-go", "opencode"} {
		if got, err := pc.ProviderType(name); err != nil || got != "openai" {
			t.Fatalf("%s ProviderType = %q, %v; want openai", name, got, err)
		}
		if !pc.RequiresAPIKey(name) {
			t.Fatalf("%s should require API key when type omitted", name)
		}
		withType := pc
		withType.Type = "openai"
		if !withType.RequiresAPIKey(name) {
			t.Fatalf("%s should still require API key with explicit type", name)
		}
	}
	cfg := Config{
		Provider: "opencode-go", ModelName: "glm-5.3",
		Providers: map[string]ProviderConfig{
			"opencode-go": {APIKey: "oc_sk_test", BaseURL: "https://opencode.ai/inference/go/openai/v1"},
		},
	}
	if err := cfg.ValidateBase(); err != nil {
		t.Fatalf("ValidateBase: %v", err)
	}
}

func TestOpenCodeSessionHeaderInjectedStableAndUserOverrideRespected(t *testing.T) {
	var mu sync.Mutex
	var sessions, agents []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sessions = append(sessions, r.Header.Get(openCodeSessionHeader))
		agents = append(agents, r.Header.Get("User-Agent"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"stub","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer srv.Close()

	cfg := Config{
		OutputDir: "/books/book-a/output/novel",
		Provider:  "opencode-go", ModelName: "glm-5.3",
		Providers: map[string]ProviderConfig{
			"opencode-go": {APIKey: "oc_sk_test", BaseURL: srv.URL},
		},
	}
	call := func(c Config) {
		t.Helper()
		ms, err := NewModelSet(c)
		if err != nil {
			t.Fatalf("NewModelSet: %v", err)
		}
		if _, err := ms.Default.Generate(context.Background(), []agentcore.Message{agentcore.UserMsg("hi")}, nil); err != nil {
			t.Fatalf("Generate: %v", err)
		}
	}
	call(cfg)
	call(cfg)

	mu.Lock()
	got := append([]string(nil), sessions...)
	ua := append([]string(nil), agents...)
	mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("requests = %d, want 2", len(got))
	}
	if !strings.HasPrefix(got[0], "ses_") || len(got[0]) <= len("ses_") {
		t.Fatalf("session header = %q", got[0])
	}
	if got[0] != got[1] {
		t.Fatalf("session header must be stable across builds: %q vs %q", got[0], got[1])
	}
	if ua[0] == "" || strings.Contains(strings.ToLower(ua[0]), "go-http-client") {
		t.Fatalf("user-agent should identify ainovel, got %q", ua[0])
	}
	if cfg.Providers["opencode-go"].Extra != nil {
		t.Fatalf("auto session injection must not mutate input config: %#v", cfg.Providers["opencode-go"].Extra)
	}

	override := cfg
	override.Providers = map[string]ProviderConfig{
		"opencode-go": {
			APIKey: "oc_sk_test", BaseURL: srv.URL,
			Extra: map[string]any{"headers": map[string]any{"x-opencode-session": "ses_custom"}},
		},
	}
	call(override)
	mu.Lock()
	last := sessions[len(sessions)-1]
	mu.Unlock()
	if last != "ses_custom" {
		t.Fatalf("explicit session header not respected: %q", last)
	}
}

func TestIsOpenCodeProviderByBaseURL(t *testing.T) {
	cases := []struct {
		name, baseURL string
		want          bool
	}{
		{"opencode-go", "", true},
		{"opencode", "", true},
		{"my-go-proxy", "https://opencode.ai/inference/go/openai/v1", true},
		{"my-zen", "https://opencode.ai/zen/go/v1", true},
		{"custom", "https://example.com/v1", false},
	}
	for _, c := range cases {
		if got := isOpenCodeProvider(c.name, ProviderConfig{BaseURL: c.baseURL}); got != c.want {
			t.Errorf("isOpenCodeProvider(%q, %q) = %v, want %v", c.name, c.baseURL, got, c.want)
		}
	}
}
