package provider

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/settings"
)

// piImportHome is a home with Pi's models.json and, unless empty, its
// auth.json. A terminal has no variables the test doesn't give it.
func piImportHome(t *testing.T, models, auth string) {
	t.Helper()
	isolate(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)                                  // Windows
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming")) // Windows: never the real Alma
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	dir := filepath.Join(home, ".pi", "agent")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"models.json": models, "auth.json": auth} {
		if body == "" {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	oldPath, oldVars := PiAuthPath, piLoginVars
	PiAuthPath = func() string { return filepath.Join(dir, "auth.json") }
	piLoginVars = func([]string) map[string]string { return nil }
	t.Cleanup(func() { PiAuthPath, piLoginVars = oldPath, oldVars })
}

func piImport(t *testing.T, refs ...string) []Provider {
	t.Helper()
	var picks []AppPick
	for _, r := range refs {
		picks = append(picks, AppPick{Source: "pi", Ref: r})
	}
	if added, err := ImportFromApps(picks); err != nil || len(added) != len(refs) {
		t.Fatalf("import %v: added %v, %v", refs, added, err)
	}
	return load().Providers
}

// A relay set up in Pi as one provider an API, each on a key of its own:
// three providers, each at its endpoint with its models. The file has a
// comment, as Pi allows.
func TestPiProvidersImported(t *testing.T) {
	piImportHome(t, `{
  "$schema": "https://pi.dev/schemas/models.schema.json",
  // the relay
  "providers": {
    "relay-gemini": {"name": "Relay Gemini", "baseUrl": "https://relay.example.com/v1beta", "api": "google-generative-ai", "apiKey": "sk-g",
      "models": [{"id": "gemini-4-argon", "name": "Gemini 4 Argon", "reasoning": true, "input": ["text", "image"], "contextWindow": 1048576, "cost": {"input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0}}]},
    "relay-gpt": {"name": "Relay GPT", "baseUrl": "https://relay.example.com/v1", "api": "openai-responses", "apiKey": "sk-o",
      "headers": {"X-Team": "core"}, "models": [{"id": "gpt-6.2-sol"}, {"id": "gpt-6.3-astra"}]},
    "relay-claude": {"baseUrl": "https://relay.example.com", "api": "anthropic-messages", "apiKey": "sk-a",
      "models": [{"id": "claude-opus-5-6", "compat": {"forceAdaptiveThinking": true}}]},
    "local": {"baseUrl": "http://localhost:11434/v1", "api": "openai-completions", "models": [{"id": "qwen2.5-coder:7b"}]}
  }
}`, "")
	// the Providers page finds them by itself
	i := slices.IndexFunc(DiscoverSources(), func(s AppSource) bool { return s.ID == "pi" && len(s.Items) == 4 })
	if i < 0 {
		t.Fatalf("Pi's providers aren't discovered: %+v", DiscoverSources())
	}
	for ref, it := range itemsOf(t, "pi") {
		if it.Status != "new" || it.Skip != "" {
			t.Fatalf("%s offered as %+v, want new", ref, it)
		}
	}
	got := map[string]Provider{}
	for _, p := range piImport(t, "relay-gemini", "relay-gpt", "relay-claude", "local") {
		got[p.Name] = p
	}
	if p := got["Relay Gemini"]; p.Gemini != "https://relay.example.com/v1beta" || p.Key != "sk-g" || !slices.Equal(p.Models, []string{"gemini-4-argon"}) {
		t.Errorf("gemini: %+v", p)
	}
	if p := got["Relay GPT"]; p.Responses != "https://relay.example.com/v1" || p.Chat != "" || p.Key != "sk-o" || p.Headers["X-Team"] != "core" || !slices.Equal(p.Models, []string{"gpt-6.2-sol", "gpt-6.3-astra"}) {
		t.Errorf("gpt: %+v", p)
	}
	if p := got["relay-claude"]; p.Anthropic != "https://relay.example.com" || p.Key != "sk-a" {
		t.Errorf("claude: %+v", p)
	}
	if p := got["local"]; p.Chat != "http://localhost:11434/v1" || p.Key != "" {
		t.Errorf("local: %+v", p)
	}
	for ref, it := range itemsOf(t, "pi") {
		if it.Status != "same" {
			t.Errorf("%s after import: %+v, want same", ref, it)
		}
	}
}

// One key of a relay's, set up in Pi once an API, is one provider with
// every endpoint, and each model is asked on the API Pi asks it on. Kept
// apart, all but the first were dropped at import as already held.
func TestPiOneKeyIsOneProvider(t *testing.T) {
	piImportHome(t, `{"providers": {
		"a-gpt": {"name": "Relay", "baseUrl": "https://relay.example.com/v1", "api": "openai-responses", "apiKey": "sk-1", "models": [{"id": "gpt-6.2-sol"}]},
		"b-glm": {"baseUrl": "https://relay.example.com", "api": "anthropic-messages", "apiKey": "sk-1", "models": [{"id": "glm-5.5"}]},
		"c-team": {"baseUrl": "https://relay.example.com/v1beta", "api": "google-generative-ai", "apiKey": "sk-1", "headers": {"X-Team": "b"}, "models": [{"id": "gemini-4-argon"}]}
	}}`, "")
	items := itemsOf(t, "pi")
	if len(items) != 2 || items["a-gpt"].From != "a-gpt, b-glm" || items["c-team"].Ref == "" {
		t.Fatalf("offered %+v, want the two on one account as one and the other headers' apart", items)
	}
	ps := piImport(t, "a-gpt", "c-team")
	i := slices.IndexFunc(ps, func(p Provider) bool { return p.Name == "Relay" })
	if i < 0 {
		t.Fatalf("%+v", ps)
	}
	p := ps[i]
	if p.Responses != "https://relay.example.com/v1" || p.Anthropic != "https://relay.example.com" || p.Gemini != "" || !slices.Equal(p.Models, []string{"gpt-6.2-sol", "glm-5.5"}) {
		t.Fatalf("%+v", p)
	}
	for m, want := range map[string]Protocol{"gpt-6.2-sol": Responses, "glm-5.5": Anthropic} {
		if api, ok := p.ModelAPI(m); !ok || api != want {
			t.Errorf("%s asked on %q (%v), want %s", m, api, ok, want)
		}
	}
}

// A model's own api and baseUrl go before its provider's. One at a second
// address for an API is left out, as are an image and a decision model.
func TestPiModelsKeepTheirAPI(t *testing.T) {
	piImportHome(t, `{"providers": {"mix": {"baseUrl": "https://mix.example.com/v1", "api": "openai-completions", "apiKey": "k", "models": [
		{"id": "glm-5.5"},
		{"id": "kimi-k3", "api": "anthropic-messages", "baseUrl": "https://mix.example.com/anthropic"},
		{"id": "elsewhere", "baseUrl": "https://other.example.com/v1"},
		{"id": "vertex", "api": "google-vertex"},
		{"id": "painter", "type": "image", "api": "openrouter-images"},
		{"id": "judge", "type": "classifier", "api": "typesafe-system-one"}
	]}}}`, "")
	p := piImport(t, "mix")[0]
	if p.Chat != "https://mix.example.com/v1" || p.Anthropic != "https://mix.example.com/anthropic" || !slices.Equal(p.Models, []string{"glm-5.5", "kimi-k3"}) {
		t.Fatalf("%+v", p)
	}
	if want := map[string]string{"mix/glm-5.5": "chat", "mix/kimi-k3": "anthropic"}; !maps.Equal(settings.Load().ModelAPIs, want) {
		t.Fatalf("model APIs %v, want %v", settings.Load().ModelAPIs, want)
	}
}

// A key as Pi resolves it: auth.json's before models.json's, a variable
// from the credential's env, magpie's environment or a terminal's, "$$"
// and "$!" for "$" and "!".
func TestPiKeyForms(t *testing.T) {
	for name, c := range map[string]struct{ key, auth, want string }{
		"literal":             {"sk-plain", "", "sk-plain"},
		"looks like a name":   {"MY_KEY", "", "MY_KEY"},
		"environment":         {"$PI_TEST_KEY", "", "from-env"},
		"braces":              {"sk-${PI_TEST_KEY}-x", "", "sk-from-env-x"},
		"terminal":            {"$PI_TEST_SHELL", "", "from-shell"},
		"escaped":             {"$!a$$b$", "", "!a$b$"},
		"auth.json first":     {"sk-plain", `{"r": {"type": "api_key", "key": "sk-stored"}}`, "sk-stored"},
		"auth.json's env":     {"sk-plain", `{"r": {"type": "api_key", "key": "$PI_TEST_KEY", "env": {"PI_TEST_KEY": "from-cred"}}}`, "from-cred"},
		"another's sign-in":   {"sk-plain", `{"openai-codex": {"type": "oauth", "access": "x"}, "zz": [1]}`, "sk-plain"},
		"auth.json, no key":   {"sk-plain", `{"r": {"type": "api_key"}}`, "sk-plain"},
		"only in auth.json":   {"", `{"r": {"type": "api_key", "key": "sk-stored"}}`, "sk-stored"},
		"auth over a command": {"!touch ran", `{"r": {"type": "api_key", "key": "sk-stored"}}`, "sk-stored"},
	} {
		t.Run(name, func(t *testing.T) {
			piImportHome(t, `{"providers": {"r": {"baseUrl": "https://r.example.com/v1", "api": "openai-completions", "apiKey": "`+c.key+`", "models": [{"id": "m"}]}}}`, c.auth)
			t.Setenv("PI_TEST_KEY", "from-env")
			piLoginVars = func([]string) map[string]string { return map[string]string{"PI_TEST_SHELL": "from-shell"} }
			if it := itemsOf(t, "pi")["r"]; it.Skip != "" || it.Provider.Key != c.want {
				t.Fatalf("key %q, skip %q; want %q", it.Provider.Key, it.Skip, c.want)
			}
		})
	}
}

// What can't come in is listed and says why, and a command is never run.
func TestPiNotImportable(t *testing.T) {
	ran := filepath.ToSlash(filepath.Join(t.TempDir(), "ran"))
	piImportHome(t, `{"providers": {
		"magpie": {"baseUrl": "https://magpie.lan.example.com/v1", "api": "openai-completions", "apiKey": "k", "models": [{"id": "m"}]},
		"gateway": {"baseUrl": "http://`+settings.GatewayAddr()+`/v1", "api": "openai-completions", "apiKey": "k", "models": [{"id": "m"}]},
		"command": {"baseUrl": "https://a.example.com/v1", "api": "openai-completions", "apiKey": "!touch '`+ran+`'", "models": [{"id": "m"}]},
		"header": {"baseUrl": "https://b.example.com/v1", "api": "openai-completions", "apiKey": "k", "headers": {"X": "!touch '`+ran+`'"}, "models": [{"id": "m"}]},
		"unset": {"baseUrl": "https://c.example.com/v1", "api": "openai-completions", "apiKey": "$PI_TEST_NOWHERE", "models": [{"id": "m"}]},
		"vertex": {"baseUrl": "https://d.example.com/v1", "api": "google-vertex", "apiKey": "k", "models": [{"id": "m"}]},
		"anthropic": {"baseUrl": "https://e.example.com/v1"},
		"openrouter": {"modelOverrides": {"x": {"name": "X"}}},
		"keyless": {"baseUrl": "https://f.example.com/v1", "api": "openai-completions", "models": [{"id": "m"}]},
		"radius": {"baseUrl": "https://g.example.com/v1", "api": "openai-completions", "oauth": "radius"}
	}}`, `{"radius": {"type": "oauth", "access": "x"}}`)
	items := itemsOf(t, "pi")
	for ref, want := range map[string]string{
		"magpie": "it points at magpie itself", "gateway": "it points at magpie itself",
		"command": piSkipCommand, "header": piSkipCommand, "unset": piSkipUnset,
		"vertex": piSkipAPI, "anthropic": piSkipAPI,
		"openrouter": "it has no base URL", "keyless": "it has no API key",
		"radius": "it is a sign-in, not a key; add the subscription in magpie",
	} {
		if it, ok := items[ref]; !ok || it.Skip != want || it.Provider.Key != "" {
			t.Errorf("%s: %+v, want skipped: %s", ref, it, want)
		}
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("magpie ran a command from Pi's models.json")
	}
}

// A file that doesn't parse says so; an empty one, or none, offers nothing.
func TestPiModelsFile(t *testing.T) {
	for name, c := range map[string]struct {
		models, auth string
		found, bad   bool
	}{
		"none":         {"", "", false, false},
		"empty":        {" \n", "", true, false},
		"no providers": {"{}", "", true, false},
		"broken":       {`{"providers": `, "", true, true},
		"broken auth":  {`{"providers": {"r": {"baseUrl": "https://r.example.com", "api": "anthropic-messages", "apiKey": "k"}}}`, "{", true, true},
		"a bad entry":  {`{"providers": {"r": {"baseUrl": 1}}}`, "", true, true},
	} {
		t.Run(name, func(t *testing.T) {
			piImportHome(t, c.models, c.auth)
			for _, s := range ImportSources() {
				if s.ID == "pi" && (s.Found != c.found || (s.Error != "") != c.bad || len(s.Items) != 0 || !strings.HasSuffix(s.Path, "models.json")) {
					t.Fatalf("%+v", s)
				}
			}
		})
	}
}
