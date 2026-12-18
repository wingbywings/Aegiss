package settings

import (
	"slices"
	"strings"
)

const (
	ModelListKey     = "AEGISS_LLM_MODEL_LIST"
	PrimaryModelKey  = "AEGISS_LLM_PRIMARY"
	FallbackOrderKey = "AEGISS_LLM_FALLBACK_ORDER"
	ExcludedKey      = "AEGISS_LLM_EXCLUDED"
)

var LegacyModels = []string{"LLM", "LLM_FALLBACK", "LLM_ALTERNATE"}

type ModelState struct {
	ID       string `json:"id"`
	Primary  bool   `json:"primary"`
	Excluded bool   `json:"excluded"`
}

func ValidModelID(id string) bool {
	if slices.Contains(LegacyModels, id) {
		return true
	}
	if !strings.HasPrefix(id, "LLM_P_") || len(id) != len("LLM_P_")+12 {
		return false
	}
	for _, r := range id[len("LLM_P_"):] {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

func parseModelIDs(raw string) ([]string, bool) {
	if raw == "" {
		return nil, true
	}
	parts := strings.Split(raw, ",")
	if len(parts) > 32 {
		return nil, false
	}
	seen := make(map[string]bool, len(parts))
	for _, id := range parts {
		if !ValidModelID(id) || seen[id] {
			return nil, false
		}
		seen[id] = true
	}
	return parts, true
}

func SchemaModelIDs(values Values) []string {
	if raw, ok := values[ModelListKey]; ok {
		if ids, valid := parseModelIDs(raw); valid {
			return ids
		}
	}
	return slices.Clone(LegacyModels)
}

func ConfiguredModelIDs(values Values) []string {
	if raw, ok := values[ModelListKey]; ok {
		if ids, valid := parseModelIDs(raw); valid {
			return ids
		}
	}
	var ids []string
	for _, id := range LegacyModels {
		prefix := "AEGISS_" + id + "_"
		for _, suffix := range []string{"PROVIDER", "MODEL", "BASE_URL", "API_KEY"} {
			if values[prefix+suffix] != "" {
				ids = append(ids, id)
				break
			}
		}
	}
	return ids
}

func ModelStates(values Values) []ModelState {
	ids := ConfiguredModelIDs(values)
	if len(ids) == 0 {
		return []ModelState{}
	}
	primary := values[PrimaryModelKey]
	if !slices.Contains(ids, primary) {
		primary = ""
		if slices.Contains(ids, "LLM") {
			primary = "LLM"
		} else {
			primary = ids[0]
		}
	}
	excluded := make(map[string]bool)
	if ids, ok := parseModelIDs(values[ExcludedKey]); ok {
		for _, id := range ids {
			excluded[id] = true
		}
	}
	delete(excluded, primary)
	ordered := make([]string, 0, len(ids))
	ordered = append(ordered, primary)
	used := map[string]bool{primary: true}
	appendID := func(id string) {
		if !used[id] && slices.Contains(ids, id) && !excluded[id] {
			ordered = append(ordered, id)
			used[id] = true
		}
	}
	if ids, ok := parseModelIDs(values[FallbackOrderKey]); ok {
		for _, id := range ids {
			appendID(id)
		}
	}
	for _, id := range ids {
		appendID(id)
	}
	for _, id := range ids {
		if !used[id] {
			ordered = append(ordered, id)
			used[id] = true
		}
	}
	states := make([]ModelState, 0, len(ordered))
	for _, id := range ordered {
		states = append(states, ModelState{ID: id, Primary: id == primary, Excluded: excluded[id]})
	}
	return states
}
