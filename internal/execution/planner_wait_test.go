package execution

import "testing"

func TestPlannerPureWait(t *testing.T) {
	for _, cmd := range []string{"sleep 240", " /bin/sleep 0.5s;", "sleep 1m 3s"} {
		if !pureWait.MatchString(cmd) {
			t.Fatal(cmd)
		}
	}
	for _, cmd := range []string{"echo sleep 1", "sleep 1; tail -1 status", "ls", "echo 1"} {
		if pureWait.MatchString(cmd) {
			t.Fatal(cmd)
		}
	}
}
