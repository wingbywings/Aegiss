package settings

import (
	"slices"
	"testing"
)

func TestPlanningPolicyIsReadOnly(t *testing.T) {
	for _, key := range []string{"AEGISS_LLM_CALL_TIMEOUT", "AEGISS_PLANNER_HEARTBEAT", "AEGISS_PLANNER_HEARTBEAT_S"} {
		t.Setenv(key, "900s")
		d := Document{Values: Values{key: "15m"}}
		values, snapshot := d.Resolve(Values{key: "15m"})
		if values[key] != "" || slices.ContainsFunc(snapshot.Fields, func(f Field) bool { return f.Key == key }) {
			t.Fatalf("legacy setting is active: %s", key)
		}
		if _, err := d.Patch(nil, Values{key: "15m"}); err != ErrInvalid {
			t.Fatalf("editing %s: %v", key, err)
		}
	}
}
