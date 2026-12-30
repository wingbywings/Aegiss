package toolguard

import "testing"

func TestInspectableReadOnlyCommand(t *testing.T) {
	allow := []string{
		`grep -c 'items 100' /workspace/i531/work/fetch_all2.log; grep 'give up\|non200' /workspace/i531/work/fetch_all2.log`,
		`python3 -c "import json; r=json.load(open('/workspace/i531/work/raw_keyset/index.json')); print(len(r))"`,
		`cd /workspace/i538 && cat fetch_log.json | wc -l`,
		`timeout 5 grep ALL_DONE /workspace/i531/work/fetch_all2.log`,
		`ls -la /workspace/i531 && test -f /workspace/i531/work/raw_keyset/index.json`,
		`sh -c 'head -n 20 /workspace/i531/work/fetch_all2.log'`,
	}
	for _, command := range allow {
		if !InspectableReadOnlyCommand(command) {
			t.Fatalf("expected inspectable: %s", command)
		}
	}
	deny := []string{
		``,
		`python3 fetch.py`,
		`cd /workspace/i538 && python3 - <<'EOF'
print("write")
EOF`,
		`python3 -c "open('/tmp/out','w').write('x')"`,
		`grep foo log > /tmp/out`,
		`nohup python3 fetch.py &`,
		`curl https://example.com`,
		`rm -rf /workspace/i531`,
		`find /workspace -name '*.json' -delete`,
		`sed -i 's/a/b/' file`,
		`echo hi | tee out.txt`,
		`cat $(ls)`,
	}
	for _, command := range deny {
		if InspectableReadOnlyCommand(command) {
			t.Fatalf("expected unsafe: %s", command)
		}
	}
}

func TestInspectableInterruptedTool(t *testing.T) {
	if !InspectableInterruptedTool("Read", "") || !InspectableInterruptedTool("WebFetch", "") {
		t.Fatal("read-only tools should stay inspectable")
	}
	if InspectableInterruptedTool("Write", "out.txt") || InspectableInterruptedTool("Bash", "python3 fetch.py") {
		t.Fatal("writes and unknown scripts must stay unsafe")
	}
	if !InspectableInterruptedTool("Bash", "grep ALL_DONE /workspace/i531/work/fetch_all2.log") {
		t.Fatal("read-only bash should be inspectable")
	}
}

func TestRecoverableOnTimeoutAndStrictMode(t *testing.T) {
	for _, tc := range []struct {
		tool, command string
		want          bool
	}{
		{"Read", "", true},
		{"WebFetch", "", true},
		{"domain_library", "", true},
		{"Write", "out.txt", true},
		{"Edit", "out.txt", true},
		{"MultiEdit", "out.txt", true},
		{"Delete", "tmp.txt", true},
		{"NotebookEdit", "nb.ipynb", true},
		{"Bash", "python3 scan.py > out.txt", true},
		{"kalshi_trade", "", false},
		{"polymarket_trade", "", false},
		{"wdk_wallet", "", false},
		{"bitget_wallet", "", false},
		{"mcp:1:place_order", "", false},
		{"unknown_external_tool", "", false},
	} {
		if got := RecoverableOnTimeout(tc.tool, tc.command); got != tc.want {
			t.Fatalf("RecoverableOnTimeout(%q, %q) = %v, want %v", tc.tool, tc.command, got, tc.want)
		}
	}
	t.Setenv("AEGISS_STRICT_TIMEOUT_PAUSE", "")
	if StrictTimeoutPause() {
		t.Fatal("expected strict mode off by default")
	}
	for _, v := range []string{"1", "true", "YES", "on"} {
		t.Setenv("AEGISS_STRICT_TIMEOUT_PAUSE", v)
		if !StrictTimeoutPause() {
			t.Fatalf("expected strict mode on for %q", v)
		}
	}
}
