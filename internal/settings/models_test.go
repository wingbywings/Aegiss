package settings

import (
	"errors"
	"slices"
	"testing"
)

func TestDynamicModelConfiguration(t *testing.T) {
	for _, field := range catalog {
		t.Setenv(field.Key, "")
	}
	const added = "LLM_P_ABCDEFGHIJKL"
	d := Document{Values: Values{
		"AEGISS_LLM_PROVIDER":          "openai",
		"AEGISS_LLM_MODEL":             "legacy-primary",
		"AEGISS_LLM_API_KEY":           "primary-secret",
		"AEGISS_LLM_FALLBACK_PROVIDER": "anthropic",
		"AEGISS_LLM_FALLBACK_MODEL":    "legacy-fallback",
		"AEGISS_LLM_FALLBACK_API_KEY":  "fallback-secret",
	}}
	_, initial := d.Resolve(nil)
	if got := modelIDs(initial.Models); !slices.Equal(got, []string{"LLM", "LLM_FALLBACK"}) {
		t.Fatalf("legacy models = %v", got)
	}
	next, err := d.Patch(nil, Values{
		ModelListKey:                    "LLM,LLM_FALLBACK," + added,
		PrimaryModelKey:                 added,
		FallbackOrderKey:                "LLM,LLM_FALLBACK",
		ExcludedKey:                     "LLM_FALLBACK",
		"AEGISS_" + added + "_PROVIDER": "openai",
		"AEGISS_" + added + "_MODEL":    "added-primary",
		"AEGISS_" + added + "_API_KEY":  "added-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, resolved := next.Resolve(nil)
	if got := modelIDs(resolved.Models); !slices.Equal(got, []string{added, "LLM", "LLM_FALLBACK"}) {
		t.Fatalf("ordered models = %v", got)
	}
	if !resolved.Models[0].Primary || !resolved.Models[2].Excluded {
		t.Fatalf("model routing = %+v", resolved.Models)
	}
	if !slices.ContainsFunc(resolved.Fields, func(f Field) bool { return f.Key == "AEGISS_"+added+"_API_KEY" && f.Set }) {
		t.Fatal("added model secret was not resolved")
	}
	for _, changes := range []Values{
		{ModelListKey: "LLM," + added, PrimaryModelKey: "LLM_ALTERNATE"},
		{ModelListKey: "LLM,LLM"},
		{ModelListKey: "LLM," + added, PrimaryModelKey: added, ExcludedKey: added},
		{ModelListKey: "LLM," + added, PrimaryModelKey: added, FallbackOrderKey: added},
	} {
		if _, err := d.Patch(nil, changes); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted invalid routing %v: %v", changes, err)
		}
	}
}

func TestModelOrderOmitsUnknownEntries(t *testing.T) {
	states := ModelStates(Values{
		ModelListKey:     "LLM,LLM_FALLBACK,LLM_ALTERNATE",
		PrimaryModelKey:  "LLM_ALTERNATE",
		FallbackOrderKey: "LLM_FALLBACK,UNKNOWN,LLM",
		ExcludedKey:      "LLM",
	})
	if got := modelIDs(states); !slices.Equal(got, []string{"LLM_ALTERNATE", "LLM_FALLBACK", "LLM"}) {
		t.Fatal(got)
	}
}

func modelIDs(models []ModelState) []string {
	ids := make([]string, 0, len(models))
	for _, model := range models {
		ids = append(ids, model.ID)
	}
	return ids
}

func TestRemoveInstanceModelWithSecret(t *testing.T) {
	for _, field := range catalog {
		t.Setenv(field.Key, "")
	}
	const key = "AEGISS_LLM_P_ABCDEFGHIJKL_API_KEY"
	t.Setenv(key, "")
	d := Document{Values: Values{ModelListKey: "LLM,LLM_P_ABCDEFGHIJKL", key: "secret"}}
	clear := Values{ModelListKey: "LLM", key: ""}
	next, err := d.Patch(nil, clear)
	if err != nil || next.Values[key] != "" {
		t.Fatal("could not clear deleted model", err)
	}
	if _, err := d.Patch(nil, Values{ModelListKey: "LLM", key: "new"}); !errors.Is(err, ErrInvalid) {
		t.Fatal("wrote to removed model")
	}
	t.Setenv(key, "locked")
	if _, err := d.Patch(nil, clear); !errors.Is(err, ErrInvalid) {
		t.Fatal("cleared a locked key")
	}
}

func TestDeploymentModelAlongsideSavedModelList(t *testing.T) {
	for _, f := range catalog {
		t.Setenv(f.Key, "")
	}
	t.Setenv("AEGISS_LLM_FALLBACK_PROVIDER", "openai")
	t.Setenv("AEGISS_LLM_FALLBACK_API_KEY", "fixture")
	d := Document{Values: Values{ModelListKey: "LLM"}}
	_, snapshot := d.Resolve(nil)
	if !slices.Equal(modelIDs(snapshot.Models), []string{"LLM", "LLM_FALLBACK"}) || d.Values[ModelListKey] != "LLM" {
		t.Fatal("missing environment model or updated saved list")
	}
	if !slices.ContainsFunc(snapshot.Fields, func(f Field) bool {
		return f.Key == "AEGISS_LLM_FALLBACK_API_KEY" && f.Locked && f.Source == "env" && f.Value == ""
	}) {
		t.Fatal("deployment credential should be locked and masked")
	}
}
