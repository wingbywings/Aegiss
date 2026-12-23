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

func TestPlannerWaitBlocked(t *testing.T) {
	blocked := []string{
		"sleep 240",
		" /bin/sleep 0.5s;",
		"sleep 1m 3s",
		"cd /workspace && sleep 120; cat p2/dump_open.log",
		"sleep 60; tail -2 p2/clob_count.log",
		"cd /workspace && sleep 290; tail -3 p2/clob_count.log; ps aux | grep clob_count | wc -l",
		"sleep 3 && sleep 3 && ls",
		"while true; do sleep 2; done",
		"until test -f done; do /usr/bin/sleep 1; done",
	}
	for _, cmd := range blocked {
		if !plannerWaitBlocked(cmd) {
			t.Fatalf("expected blocked: %q", cmd)
		}
	}
	allowed := []string{
		"echo sleep 120",
		`grep "sleep 60" app.log`,
		"sleep 1; tail -1 status",
		"sleep 5 && ls",
		"ls -la",
		"echo 1",
	}
	for _, cmd := range allowed {
		if plannerWaitBlocked(cmd) {
			t.Fatalf("expected allowed: %q", cmd)
		}
	}
}
