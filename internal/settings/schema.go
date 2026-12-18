package settings

import (
	"errors"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/wingbywings/Aegiss/internal/egressproxy"
	"github.com/wingbywings/Aegiss/llmhttp"
)

type Values map[string]string

func (v Values) Get(key string) string { return v[key] }

type Field struct {
	Key    string `json:"key"`
	Group  string `json:"group"`
	Kind   string `json:"kind"`
	Source string `json:"source"`
	Value  string `json:"value,omitempty"`
	Set    bool   `json:"set"`
	Locked bool   `json:"locked"`
}

var catalog = fields(LegacyModels)

func fields(modelIDs []string) []Field {
	var list []Field
	add := func(group, prefix, keys string) {
		for _, part := range strings.Fields(keys) {
			name, kind, _ := strings.Cut(part, ":")
			if kind == "" {
				kind = "text"
			}
			list = append(list, Field{Group: group, Key: "AEGISS_" + prefix + name, Kind: kind})
		}
	}
	for _, f := range []Field{
		{Group: "LLM_ROUTING", Key: ModelListKey, Kind: "model-list"},
		{Group: "LLM_ROUTING", Key: PrimaryModelKey, Kind: "model-primary"},
		{Group: "LLM_ROUTING", Key: FallbackOrderKey, Kind: "model-order"},
		{Group: "LLM_ROUTING", Key: ExcludedKey, Kind: "model-exclusions"},
	} {
		list = append(list, f)
	}
	for _, id := range modelIDs {
		add(id, id+"_", "PROVIDER:provider MODEL BASE_URL:url API_KEY:secret PROXY:secret THINKING_TYPE:thinking REASONING_EFFORT:effort MAX_TOKENS_FIELD:tokens")
		if strings.HasPrefix(id, "LLM") {
			add(id, id+"_", "INPUT_MICROS:price OUTPUT_MICROS:price")
		}
	}
	add("VAULT", "", "CREDENTIAL_KEY:secret PROJECT_ARCHIVE_KEY:secret")
	for _, id := range []string{"EMBEDDING", "EMBEDDING_STANDBY"} {
		add(id, id+"_", "URL:url MODEL DIMENSIONS:dimensions API_KEY:secret ALLOW_HTTP:bool CA_FILE:path")
	}
	add("NETWORK", "", "GLOBAL_PROXY:proxy NO_PROXY")
	add("WEBSEARCH", "WEBSEARCH_", "PROVIDER:websearch-provider")
	add("WEBSEARCH_TAVILY", "WEBSEARCH_TAVILY_", "API_KEY:secret BASE_URL:url")
	add("WEBSEARCH_BRAVE", "WEBSEARCH_BRAVE_", "API_KEY:secret BASE_URL:url")
	add("WEBSEARCH_SERPER", "WEBSEARCH_SERPER_", "API_KEY:secret BASE_URL:url")
	add("WEBSEARCH_SEARXNG", "WEBSEARCH_SEARXNG_", "BASE_URL:url ALLOW_HTTP:bool")
	add("MCP", "MCP_", "READ_TOKEN:secret WRITE_TOKEN:secret")
	add("WEBHOOK", "WEBHOOK_", "PROJECT:project TOKEN:secret")
	add("DEPLOYMENT", "", "LISTEN:host DATA_DIR:host PG_DSN:secret CONFIG:host SELFUPDATE:host SETTINGS_ROOT:host")
	return list
}

const legacyMCPProject = "AEGISS_MCP_PROJECT"

type Snapshot struct {
	Webhooks       map[int64]WebhookStatus `json:"webhooks"`
	LegacyMCP      string                  `json:"legacy_mcp,omitempty"`
	ResourceErrors map[string]string       `json:"resource_errors,omitempty"`
	Warnings       []string                `json:"warnings,omitempty"`
	Initialized    map[string]bool         `json:"initialized,omitempty"`
	Revision       int                     `json:"revision"`
	Fields         []Field                 `json:"fields"`
	Models         []ModelState            `json:"models"`
}

func (d Document) Resolve(host Values) (Values, Snapshot) {
	values := maps.Clone(d.Values)
	retireConnectors(values)
	// Never expand a previously scoped CLI browser to all domains on upgrade.
	for old, key := range playwrightKeys {
		if env := playwrightEnv(old, key); env != "" {
			values[key] = env
		}
	}
	// Older encrypted documents may still contain user-defined planning limits.
	delete(values, "AEGISS_LLM_CALL_TIMEOUT")
	delete(values, "AEGISS_PLANNER_HEARTBEAT")
	delete(values, "AEGISS_PLANNER_HEARTBEAT_S")
	// Preserve the scope of existing connections until explicitly replaced.
	for _, prefix := range embeddingPrefixes {
		for _, suffix := range []string{"PROJECT", "CREDENTIAL_ID", "CREDENTIAL_VERSION"} {
			if value := os.Getenv(prefix + suffix); value != "" {
				values[prefix+suffix] = value
			}
		}
	}
	modelValues := maps.Clone(values)
	for _, key := range []string{ModelListKey, PrimaryModelKey, FallbackOrderKey, ExcludedKey} {
		if value := os.Getenv(key); value != "" {
			modelValues[key] = value
		}
		if value := host[key]; value != "" {
			modelValues[key] = value
		}
	}
	// A list saved by the old Web editor can predate deployment models.
	// Include newly configured environment connections without changing the file.
	if raw, ok := modelValues[ModelListKey]; ok && os.Getenv(ModelListKey) == "" && host[ModelListKey] == "" {
		ids, valid := parseModelIDs(raw)
		if valid {
			for _, id := range LegacyModels {
				if os.Getenv("AEGISS_"+id+"_PROVIDER") != "" && !slices.Contains(ids, id) && len(ids) < 32 {
					ids = append(ids, id)
				}
			}
			modelValues[ModelListKey] = strings.Join(ids, ",")
			values[ModelListKey] = modelValues[ModelListKey]
		}
	}
	result := Snapshot{Revision: d.Revision, Fields: fields(SchemaModelIDs(modelValues)), Models: []ModelState{}}
	// A legacy binding is only a migration marker. Never promote old
	// single-domain secrets to instance-wide credentials on upgrade.
	if values[legacyMCPProject] != "" {
		result.LegacyMCP = "web"
		// An environment token could have used the saved domain too.
		for _, key := range []string{"AEGISS_MCP_READ_TOKEN", "AEGISS_MCP_WRITE_TOKEN"} {
			if os.Getenv(key) != "" || host[key] != "" {
				result.LegacyMCP = "env"
			}
		}
	}
	delete(values, legacyMCPProject)
	if os.Getenv(legacyMCPProject) != "" || host[legacyMCPProject] != "" {
		result.LegacyMCP = "env"
	}
	for i := range result.Fields {
		f := &result.Fields[i]
		key := f.Key
		f.Source = "default"
		if values[key] != "" {
			f.Source = "web"
		}
		if value := os.Getenv(key); value != "" {
			values[key] = value
			f.Source = "env"
			f.Locked = true
		}
		if value := host[key]; value != "" {
			values[key] = value
			f.Source = "host"
		}
		if key == "AEGISS_LLM_API_KEY" && !f.Locked && os.Getenv("AEGISS_LLM_PROVIDER") != "" {
			for _, alias := range providerKeys(values["AEGISS_LLM_PROVIDER"]) {
				if value := os.Getenv(alias); value != "" {
					values[key] = value
					f.Source = "env"
					f.Locked = true
					break
				}
			}
		}
		if f.Group == "MCP" && result.LegacyMCP != "" {
			delete(values, key)
			f.Locked = result.LegacyMCP != "web"
		}
		f.Set = values[key] != ""
		f.Locked = f.Locked || f.Group == "WEBHOOK" || f.Group == "DEPLOYMENT" || f.Kind == "host" || (key == "AEGISS_CREDENTIAL_KEY" && f.Set)
		if f.Kind != "secret" {
			f.Value = values[key]
			if (f.Kind == "url" && strings.ContainsAny(f.Value, "@?#")) || (f.Kind == "proxy" && strings.Contains(f.Value, "@")) {
				f.Value = ""
				f.Kind = "secret"
			}
		}
	}
	result.Webhooks = d.webhookStatus(values, os.Getenv(webhookToken) != "" || host[webhookToken] != "")
	result.Models = ModelStates(values)
	return values, result
}

func providerKeys(provider string) []string {
	switch provider {
	case "openai", "openai-responses":
		return []string{"OPENAI_API_KEY"}
	case "anthropic":
		return []string{"ANTHROPIC_API_KEY"}
	case "gemini":
		return []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"}
	}
	return nil
}

var embeddingPrefixes = []string{"AEGISS_EMBEDDING_", "AEGISS_EMBEDDING_STANDBY_"}
var ErrEmbeddingDestination = errors.New("replace_embedding_key")
var ErrWebSearchDestination = errors.New("replace_websearch_key")
var ErrInvalid = errors.New("invalid_settings")
var ErrDestination = errors.New("replace_model_key")
var ErrPath = errors.New("invalid_settings_path")

func (d Document) Patch(host, changes Values) (Document, error) {
	before, previous := d.Resolve(host)
	prospective := maps.Clone(d.Values)
	if value, ok := changes[ModelListKey]; ok {
		if value == "" {
			delete(prospective, ModelListKey)
		} else {
			prospective[ModelListKey] = value
		}
	}
	_, editable := (Document{Values: prospective}).Resolve(host)
	next := d
	next.Revision++
	next.Values = maps.Clone(d.Values)
	if previous.LegacyMCP == "web" && (changes["AEGISS_MCP_READ_TOKEN"] != "" || changes["AEGISS_MCP_WRITE_TOKEN"] != "") {
		// Replacing one token must not reactivate the other one.
		delete(next.Values, legacyMCPProject)
		delete(next.Values, "AEGISS_MCP_READ_TOKEN")
		delete(next.Values, "AEGISS_MCP_WRITE_TOKEN")
	}
	for key, value := range changes {
		i := slices.IndexFunc(editable.Fields, func(f Field) bool { return f.Key == key })
		// A deleted model is absent from the new schema. Allow only an
		// explicit clear of its previously editable fields, including secrets.
		if i < 0 && value == "" && slices.ContainsFunc(previous.Fields, func(f Field) bool {
			return f.Key == key && ValidModelID(f.Group) && !f.Locked
		}) {
			delete(next.Values, key)
			continue
		}
		if i < 0 || editable.Fields[i].Locked || !valid(editable.Fields[i], value) {
			return d, ErrInvalid
		}
		if value == "" {
			delete(next.Values, key)
		} else {
			next.Values[key] = value
		}
	}
	for _, prefix := range embeddingPrefixes {
		if url, edited := changes[prefix+"URL"]; (edited && url == "") || changes[prefix+"API_KEY"] != "" {
			for _, suffix := range []string{"PROJECT", "CREDENTIAL_ID", "CREDENTIAL_VERSION"} {
				delete(next.Values, prefix+suffix)
			}
		}
	}
	after, _ := next.Resolve(host)
	for _, prefix := range embeddingPrefixes {
		destinationChanged := before[prefix+"URL"] != after[prefix+"URL"] || before[prefix+"CA_FILE"] != after[prefix+"CA_FILE"]
		if destinationChanged && ((after[prefix+"API_KEY"] != "" && changes[prefix+"API_KEY"] == "") || after[prefix+"CREDENTIAL_ID"] != "") {
			return d, ErrEmbeddingDestination
		}
	}
	for _, prefix := range []string{"AEGISS_WEBSEARCH_TAVILY_", "AEGISS_WEBSEARCH_BRAVE_", "AEGISS_WEBSEARCH_SERPER_"} {
		destChanged := llmhttp.NormalizeBaseURL(before[prefix+"BASE_URL"]) != llmhttp.NormalizeBaseURL(after[prefix+"BASE_URL"])
		if after[prefix+"API_KEY"] != "" && destChanged && changes[prefix+"API_KEY"] == "" {
			return d, ErrWebSearchDestination
		}
	}
	modelIDs := append(slices.Clone(SchemaModelIDs(before)), SchemaModelIDs(after)...)
	slices.Sort(modelIDs)
	modelIDs = slices.Compact(modelIDs)
	for _, id := range modelIDs {
		prefix := "AEGISS_" + id + "_"
		key := prefix + "API_KEY"
		// Changing a destination must never forward a retained or environment
		// secret to a different service, including via the connection test.
		endpointChanged := llmhttp.NormalizeBaseURL(after[prefix+"BASE_URL"]) != llmhttp.NormalizeBaseURL(before[prefix+"BASE_URL"]) ||
			after[prefix+"PROXY"] != before[prefix+"PROXY"]
		providerChanged := after[prefix+"PROVIDER"] != "" && before[prefix+"PROVIDER"] != after[prefix+"PROVIDER"]
		if after[key] != "" && (endpointChanged || providerChanged) && changes[key] == "" {
			return d, ErrDestination
		}
		if (after[prefix+"INPUT_MICROS"] == "") != (after[prefix+"OUTPUT_MICROS"] == "") {
			return d, ErrInvalid
		}
	}
	ids := ConfiguredModelIDs(after)
	known := make(map[string]bool, len(ids))
	for _, id := range ids {
		known[id] = true
	}
	if primary := after[PrimaryModelKey]; primary != "" && !known[primary] {
		return d, ErrInvalid
	}
	for _, key := range []string{FallbackOrderKey, ExcludedKey} {
		configured, _ := parseModelIDs(after[key])
		for _, id := range configured {
			if !known[id] || (key == FallbackOrderKey && id == after[PrimaryModelKey]) {
				return d, ErrInvalid
			}
		}
	}
	if after[PrimaryModelKey] != "" {
		excluded, _ := parseModelIDs(after[ExcludedKey])
		if slices.Contains(excluded, after[PrimaryModelKey]) {
			return d, ErrInvalid
		}
	}
	if after["AEGISS_MCP_READ_TOKEN"] != "" && after["AEGISS_MCP_READ_TOKEN"] == after["AEGISS_MCP_WRITE_TOKEN"] {
		return d, ErrInvalid
	}
	return next, nil
}

func valid(f Field, v string) bool {
	if v == "" {
		return true
	}
	if len(v) > 8192 || strings.ContainsAny(v, "\x00\r\n") || strings.TrimSpace(v) != v {
		return false
	}
	n, err := strconv.ParseInt(v, 10, 64)
	switch f.Kind {
	case "model-list", "model-order", "model-exclusions":
		_, ok := parseModelIDs(v)
		return ok
	case "model-primary":
		return ValidModelID(v)
	case "provider":
		return len(providerKeys(v)) > 0
	case "websearch-provider":
		return slices.Contains([]string{"auto", "tavily", "brave", "serper", "searxng", "duckduckgo", "disabled"}, v)
	case "thinking":
		return v == "enabled" || v == "disabled"
	case "effort":
		return slices.Contains([]string{"low", "medium", "high", "xhigh", "max"}, v)
	case "tokens":
		return v == "max_tokens" || v == "max_completion_tokens"
	case "bool":
		return v == "0" || v == "1"
	case "project", "id":
		return err == nil && n > 0
	case "price":
		return err == nil && n >= 0 && n <= 1000000
	case "dimensions":
		return err == nil && n >= 2 && n <= 4096
	case "proxy":
		_, e := egressproxy.ValidateProxyURL(v)
		return e == nil
	case "url":
		u, e := url.Parse(v)
		return e == nil && u.Hostname() != "" && u.User == nil && !strings.ContainsAny(v, "?#") && (u.Scheme == "https" || u.Scheme == "http")
	}
	if strings.HasSuffix(f.Key, "_PROXY") && f.Key != "AEGISS_NO_PROXY" {
		_, e := egressproxy.ValidateProxyURL(v)
		return e == nil
	}
	if strings.HasSuffix(f.Key, "_TOKEN") || strings.HasSuffix(f.Key, "_SECRET") {
		return len(v) >= 32
	}
	return true
}

// Resolve Web-supplied paths against the operator's resource boundary on
// each activation, including after a process restart.
func (d Document) CheckPaths(values Values) error {
	paths := catalog
	const ca = "AEGISS_PLAYWRIGHT_CA_FILE"
	if d.Values[ca] != "" && playwrightEnv("AEGISS_BROWSER_LIVE_CA_FILE", ca) == "" {
		paths = append(slices.Clone(catalog), Field{Key: ca, Kind: "path"})
	}
	for _, f := range paths {
		if f.Kind != "path" || d.Values[f.Key] == "" || os.Getenv(f.Key) != "" {
			continue
		}
		root, err := filepath.EvalSymlinks(values["AEGISS_SETTINGS_ROOT"])
		path, e := filepath.EvalSymlinks(values[f.Key])
		rel, rerr := filepath.Rel(root, path)
		if err != nil || e != nil || rerr != nil || !filepath.IsAbs(root) || !filepath.IsLocal(rel) {
			return ErrPath
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 4<<20 {
			return ErrPath
		}
		values[f.Key] = path
	}
	return nil
}
