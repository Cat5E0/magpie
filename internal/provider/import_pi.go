package provider

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tidwall/jsonc"
	"github.com/yetone/magpie/internal/edit"
	"github.com/yetone/magpie/internal/lazyre"
	"github.com/yetone/magpie/internal/proc"
)

// Pi's custom providers, as its models.json keeps them beside auth.json:
// an id to a base URL, an API, a key, headers and models (read from
// @earendil-works/pi-coding-agent 1.12.0: docs/models-configuration.md,
// core/model-config.js, core/resolve-config-value.js). A model may name an
// API and a base URL of its own over its provider's. A key stored for the
// provider in auth.json (/login) goes before the apiKey in models.json.
//
// A key or a header may name variables ($NAME, ${NAME}), read as a
// terminal's pi has them, or be a command's output (!command). Pi runs
// that; magpie never does, as the Providers page reads this file unasked.

// piLoginVars is what a terminal opened now has for variables (a var for
// tests).
var piLoginVars = proc.LoginVars

const (
	piSkipCommand = "a command gives its key or a header, and magpie doesn't run it"
	piSkipUnset   = "a variable its key or a header names isn't set"
	piSkipAPI     = "it names no API magpie speaks"
)

// piAPIs are Pi's APIs by the protocol magpie asks them on. The rest
// (Bedrock's, Vertex's, Mistral's own, a sign-in's) have none here.
var piAPIs = map[string]Protocol{
	"openai-completions":     Chat,
	"openai-responses":       Responses,
	"azure-openai-responses": Responses,
	"anthropic-messages":     Anthropic,
	"google-generative-ai":   Gemini,
}

type piModel struct {
	Type    string `json:"type"`
	ID      string `json:"id"`
	API     string `json:"api"`
	BaseURL string `json:"baseUrl"`
}

type piCustom struct {
	Name    string            `json:"name"`
	BaseURL string            `json:"baseUrl"`
	API     string            `json:"api"`
	APIKey  string            `json:"apiKey"`
	Headers map[string]string `json:"headers"`
	Models  []piModel         `json:"models"`
}

// piStored is a credential in Pi's auth.json. Env's values go before the
// environment's for its provider.
type piStored struct {
	Type string            `json:"type"`
	Key  string            `json:"key"`
	Env  map[string]string `json:"env"`
}

func piModelsPath() string {
	auth := PiAuthPath()
	if auth == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(auth), "models.json")
}

func readPiModels(path string) ([]AppImport, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file struct {
		Providers map[string]json.RawMessage `json:"providers"`
	}
	if raw = edit.TrimBOM(raw); len(strings.TrimSpace(string(raw))) == 0 {
		return nil, nil
	}
	if err := json.Unmarshal(jsonc.ToJSON(raw), &file); err != nil {
		return nil, errors.New("Pi's models.json: " + err.Error())
	}
	if len(file.Providers) == 0 {
		return nil, nil
	}
	stored, err := readPiAuth(filepath.Join(filepath.Dir(path), "auth.json"))
	if err != nil {
		return nil, err
	}
	var out []AppImport
	for _, id := range slices.Sorted(maps.Keys(file.Providers)) {
		it := AppImport{Ref: id, From: id}
		var c piCustom
		if err := json.Unmarshal(file.Providers[id], &c); err != nil {
			return nil, errors.New("Pi's models.json: " + id + ": " + err.Error())
		}
		if c.Name = strings.TrimSpace(c.Name); c.Name == "" {
			c.Name = id
		}
		var cred piStored
		if json.Unmarshal(stored[id], &cred) != nil {
			cred = piStored{} // none stored, or one Pi can't read either
		}
		it.Provider, it.apis, it.Skip = piProviderOf(id, c, cred)
		if it.Skip != "" {
			it.Provider, it.apis = Provider{Name: c.Name}, nil
		}
		if !piFold(out, it) {
			out = append(out, it)
		}
	}
	return out, nil
}

// piProviderOf is the provider magpie would add for Pi's provider id, and
// the API each of its models is asked on, or why it can't be imported.
func piProviderOf(id string, c piCustom, cred piStored) (Provider, map[string]Protocol, string) {
	if id == "magpie" {
		return Provider{}, nil, "it points at magpie itself"
	}
	if cred.Type == "oauth" {
		return Provider{}, nil, "it is a sign-in, not a key; add the subscription in magpie"
	}
	eps, models, apis, skip := piEndpoints(c)
	if skip != "" {
		return Provider{}, nil, skip
	}
	key := c.APIKey
	if cred.Type == "api_key" && cred.Key != "" {
		key = cred.Key
	}
	key, skip = piValue(key, cred.Env)
	if skip != "" {
		return Provider{}, nil, skip
	}
	headers := map[string]string{}
	for k, v := range c.Headers {
		if headers[k], skip = piValue(v, cred.Env); skip != "" {
			return Provider{}, nil, skip
		}
	}
	p, skip := imported(c.Name, strings.TrimSpace(key), eps, models)
	if skip == "" {
		p.Headers = cleanHeaders(headers)
	}
	return p, apis, skip
}

// piEndpoints are the base URLs c's chat models are asked at, by protocol,
// with those models and the API of each. A provider here has one base URL
// a protocol: a model at a second one is left out, as is one on an API
// magpie doesn't speak, or it would be asked where it isn't served.
func piEndpoints(c piCustom) (eps endpoints, models []string, apis map[string]Protocol, skip string) {
	slot := map[Protocol]*string{Chat: &eps.chat, Responses: &eps.responses, Anthropic: &eps.anthropic, Gemini: &eps.gemini}
	based := false
	// at says whether c is asked at base on api, taking base for that
	// API when it has none yet
	at := func(api, base string) (Protocol, bool) {
		if api == "" {
			api = c.API
		}
		if strings.TrimSpace(base) == "" {
			base = c.BaseURL
		}
		if base = cleanBase(base); base == "" {
			return "", false
		}
		based = true
		proto, ok := piAPIs[api]
		if !ok {
			return "", false
		}
		if *slot[proto] == "" {
			*slot[proto] = base
		}
		return proto, *slot[proto] == base
	}
	apis = map[string]Protocol{}
	chat := 0
	for _, m := range c.Models {
		if m.ID == "" || m.Type != "" && m.Type != "chat" {
			continue // an image or decision model, on an API of its own
		}
		chat++
		if proto, ok := at(m.API, m.BaseURL); ok {
			models = append(models, m.ID)
			apis[m.ID] = proto
		}
	}
	if chat == 0 {
		at("", "")
	}
	switch {
	case !based:
		skip = "it has no base URL"
	case eps == endpoints{}:
		skip = piSkipAPI
	}
	return eps, cleanList(models), apis, skip
}

// piFold adds it to the provider in have with the same account, and says
// whether it did. Pi has one API a provider, so a relay whose one key
// serves GPT on Responses and Claude on Messages is two of Pi's and one of
// magpie's. Those with two base URLs for one API stay apart.
func piFold(have []AppImport, it AppImport) bool {
	if it.Skip != "" {
		return false
	}
	for i := range have {
		h := &have[i]
		if h.Skip != "" || h.Provider.Preset != it.Provider.Preset || !sameProvider(h.Provider, it.Provider) {
			continue
		}
		a, b := h.Provider, it.Provider
		pairs := [][2]string{{a.Chat, b.Chat}, {a.Responses, b.Responses}, {a.Anthropic, b.Anthropic}, {a.Gemini, b.Gemini}}
		if slices.ContainsFunc(pairs, func(u [2]string) bool { return u[0] != "" && u[1] != "" && u[0] != u[1] }) {
			continue
		}
		// a model both have is asked on the first's API
		for m, api := range it.apis {
			if _, ok := h.apis[m]; !ok {
				h.apis[m] = api
			}
		}
		p := &h.Provider
		for _, f := range []struct {
			dst *string
			src string
		}{{&p.Chat, b.Chat}, {&p.Responses, b.Responses}, {&p.Anthropic, b.Anthropic}, {&p.Gemini, b.Gemini}} {
			if *f.dst == "" {
				*f.dst = f.src
			}
		}
		p.Models = cleanList(append(p.Models, b.Models...))
		h.From += ", " + it.From
		return true
	}
	return false
}

// piRef is what Pi reads after a "$": an escaped "$" or "!", or a
// variable's name, in braces or not. Any other "$" is itself.
var piRef = lazyre.New(`\$(?:([$!])|\{([A-Za-z_][A-Za-z0-9_]*)\}|([A-Za-z_][A-Za-z0-9_]*))`)

// piValue is a key or a header's value as Pi resolves it, or why magpie
// can't: a command's output, or a variable set nowhere.
func piValue(s string, env map[string]string) (v, skip string) {
	if strings.HasPrefix(s, "!") {
		return "", piSkipCommand
	}
	v = piRef.ReplaceAllStringFunc(s, func(ref string) string {
		m := piRef.FindStringSubmatch(ref)
		if m[1] != "" {
			return m[1]
		}
		name := m[2] + m[3]
		for _, from := range []func() string{
			func() string { return env[name] },
			func() string { return os.Getenv(name) },
			func() string { return piLoginVars([]string{name})[name] },
		} {
			if v := from(); v != "" {
				return v
			}
		}
		skip = piSkipUnset
		return ""
	})
	if skip != "" {
		return "", skip
	}
	return v, ""
}
