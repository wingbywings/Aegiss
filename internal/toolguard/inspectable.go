package toolguard

import (
	"os"
	"path"
	"strings"
	"unicode"
)

// InspectableInterruptedTool reports whether an interrupted tool can be
// verified from the workspace without replaying a write or external side effect.
func InspectableInterruptedTool(tool, command string) bool {
	switch tool {
	case "Read", "WebFetch", "domain_library":
		return true
	case "Bash":
		return InspectableReadOnlyCommand(command)
	default:
		return false
	}
}

// RecoverableOnTimeout reports whether an interrupted tool call during a
// worker timeout is limited to local sandbox/workspace operations that
// Planner can inspect and recover from without risking duplicate irreversible
// external side effects (such as trades, wallet transfers, or external MCP writes).
func RecoverableOnTimeout(tool, command string) bool {
	if InspectableInterruptedTool(tool, command) {
		return true
	}
	switch tool {
	case "Write", "Edit", "MultiEdit", "Delete", "NotebookEdit", "Bash":
		return true
	default:
		return false
	}
}

// StrictTimeoutPause reports whether strict protective-pause mode is enabled,
// forcing any non-read-only unconfirmed receipt on worker timeout to pause.
func StrictTimeoutPause() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("AEGISS_STRICT_TIMEOUT_PAUSE"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// InspectableReadOnlyCommand reports whether a shell command is conservatively
// read-only. Unknown, write-capable, or background commands return false.
func InspectableReadOnlyCommand(command string) bool {
	command = strings.TrimSpace(command)
	if command == "" || hasUnsafeShellSyntax(command) {
		return false
	}
	segments := splitInspectableCommands(command)
	if len(segments) == 0 {
		return false
	}
	for _, segment := range segments {
		if !inspectableSegment(segment, 0) {
			return false
		}
	}
	return true
}

func inspectableSegment(segment string, depth int) bool {
	if depth > 4 {
		return false
	}
	toks := shellTokens(segment)
	toks = skipEnvAssignments(toks)
	if len(toks) == 0 {
		return false
	}
	cmd := commandBase(toks[0])
	args := toks[1:]
	switch cmd {
	case "timeout":
		rest := skipTimeoutArgs(args)
		if len(rest) == 0 {
			return false
		}
		return inspectableSegment(strings.Join(rest, " "), depth+1)
	case "env":
		rest := skipEnvAssignments(skipFlags(args))
		if len(rest) == 0 {
			return true
		}
		return inspectableSegment(strings.Join(rest, " "), depth+1)
	case "command", "builtin", "nice", "ionice":
		rest := skipFlags(args)
		if len(rest) == 0 {
			return false
		}
		return inspectableSegment(strings.Join(rest, " "), depth+1)
	case "sh", "bash", "zsh", "dash":
		inner, ok := shellDashC(args)
		return ok && InspectableReadOnlyCommand(inner)
	case "xargs":
		rest := skipXargsArgs(args)
		if len(rest) == 0 {
			return false
		}
		return inspectableSegment(strings.Join(rest, " "), depth+1)
	case "python", "python2", "python3":
		return inspectablePython(args)
	case "find":
		return inspectableFind(args)
	case "sed":
		return !hasAnyFlag(args, "-i", "--in-place")
	case "awk", "gawk", "mawk":
		return inspectableAwk(args)
	case "sort":
		return !hasAnyFlag(args, "-o", "--output")
	case "uniq":
		return countNonFlags(args) <= 1
	case "jq":
		return !hasAnyFlag(args, "--in-place")
	default:
		return readOnlyCommands[cmd]
	}
}

var readOnlyCommands = map[string]bool{
	"cd": true, "pwd": true, "ls": true, "ll": true, "dir": true, "stat": true,
	"file": true, "wc": true, "head": true, "tail": true, "cat": true, "nl": true,
	"grep": true, "egrep": true, "fgrep": true, "rg": true, "echo": true, "printf": true,
	"true": true, "false": true, "test": true, "[": true, "sleep": true, "date": true,
	"uname": true, "whoami": true, "id": true, "hostname": true, "basename": true,
	"dirname": true, "realpath": true, "readlink": true, "which": true, "type": true,
	"diff": true, "cmp": true, "comm": true, "cut": true, "tr": true, "paste": true,
	"sha256sum": true, "md5sum": true, "shasum": true, "cksum": true, "od": true,
	"hexdump": true, "strings": true, "ps": true, "df": true, "du": true, "printenv": true,
	"seq": true, "yes": true, "column": true, "expand": true, "unexpand": true,
	"rev": true, "fold": true, "fmt": true, "join": true, "tsort": true,
}

func inspectablePython(args []string) bool {
	code, ok := pythonDashC(args)
	if !ok {
		return false
	}
	lower := strings.ToLower(code)
	for _, needle := range []string{
		"open(", ".write(", "write_text", "write_bytes", "writelines",
		"urllib", "requests.", "subprocess", "os.system", "os.remove", "os.unlink",
		"os.rename", "os.replace", "os.mkdir", "os.makedirs", "shutil.", "socket.",
		"http.client", "json.dump", "to_csv", "savefig", "exec(", "eval(",
		"path.write", ".unlink(", ".rename(", "os.replace", "chmod(",
	} {
		if strings.Contains(lower, needle) {
			if needle == "open(" && pythonOpenReadOnly(code) {
				continue
			}
			return false
		}
	}
	return strings.TrimSpace(code) != ""
}

func pythonOpenReadOnly(code string) bool {
	lower := strings.ToLower(code)
	for _, mode := range []string{
		",'w'", `, "w"`, ", 'w'", `,"w"`,
		",'a'", `, "a"`, ", 'a'", `,"a"`,
		",'x'", `, "x"`, ", 'x'", `,"x"`,
		",'r+'", `, "r+"`, ", 'r+'", `,"r+"`,
		",'w+'", `, "w+"`, ", 'w+'", `,"w+"`,
		",'wb'", `, "wb"`, ", 'wb'", `,"wb"`,
		"mode='w'", `mode="w"`, "mode='a'", `mode="a"`,
	} {
		if strings.Contains(lower, mode) {
			return false
		}
	}
	return true
}

func inspectableFind(args []string) bool {
	for _, arg := range args {
		switch arg {
		case "-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprintf", "-fls", "-fprint0":
			return false
		}
	}
	return true
}

func inspectableAwk(args []string) bool {
	joined := strings.Join(args, " ")
	return !strings.Contains(joined, ">") && !strings.Contains(joined, "system(")
}

func pythonDashC(args []string) (string, bool) {
	for i := 0; i < len(args); i++ {
		if args[i] == "-c" && i+1 < len(args) {
			return args[i+1], true
		}
		if strings.HasPrefix(args[i], "-") {
			continue
		}
		return "", false
	}
	return "", false
}

func shellDashC(args []string) (string, bool) {
	for i := 0; i < len(args); i++ {
		if args[i] == "-c" || args[i] == "-lc" || args[i] == "-ic" {
			if i+1 < len(args) {
				return args[i+1], true
			}
			return "", false
		}
	}
	return "", false
}

func skipTimeoutArgs(args []string) []string {
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") {
		if (args[i] == "-s" || args[i] == "-k" || args[i] == "--signal" || args[i] == "--kill-after") && i+1 < len(args) {
			i += 2
			continue
		}
		i++
	}
	if i < len(args) {
		i++ // duration
	}
	if i > len(args) {
		return nil
	}
	return args[i:]
}

func skipXargsArgs(args []string) []string {
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") {
		if (args[i] == "-I" || args[i] == "-n" || args[i] == "-P" || args[i] == "-d" || args[i] == "-L" || args[i] == "-s" || args[i] == "-E") && i+1 < len(args) {
			i += 2
			continue
		}
		i++
	}
	return args[i:]
}

func skipFlags(args []string) []string {
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") {
		i++
	}
	return args[i:]
}

func skipEnvAssignments(toks []string) []string {
	i := 0
	for i < len(toks) && strings.Contains(toks[i], "=") && !strings.HasPrefix(toks[i], "-") && !strings.HasPrefix(toks[i], "=") {
		i++
	}
	return toks[i:]
}

func hasAnyFlag(args []string, flags ...string) bool {
	for _, arg := range args {
		for _, flag := range flags {
			if arg == flag || strings.HasPrefix(arg, flag+"=") {
				return true
			}
		}
	}
	return false
}

func countNonFlags(args []string) int {
	n := 0
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			n++
		}
	}
	return n
}

func commandBase(tok string) string {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return ""
	}
	return strings.ToLower(path.Base(tok))
}

func hasUnsafeShellSyntax(src string) bool {
	var quote rune
	escaped := false
	runes := []rune(src)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != 0 {
			if c == '\\' && quote == '"' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\\':
			escaped = true
		case '\'', '"':
			quote = c
		case '`':
			return true
		case '$':
			if i+1 < len(runes) && runes[i+1] == '(' {
				return true
			}
		case '<':
			if i+1 < len(runes) && (runes[i+1] == '<' || runes[i+1] == '(') {
				return true
			}
		case '>':
			return true
		case '&':
			if i+1 < len(runes) && runes[i+1] == '&' {
				i++
				continue
			}
			return true
		}
	}
	return quote != 0
}

func splitInspectableCommands(src string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	escaped := false
	flush := func() {
		s := strings.TrimSpace(cur.String())
		if s != "" {
			out = append(out, s)
		}
		cur.Reset()
	}
	runes := []rune(src)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		if escaped {
			cur.WriteRune(c)
			escaped = false
			continue
		}
		if quote != 0 {
			cur.WriteRune(c)
			if c == '\\' && quote == '"' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\\':
			escaped = true
			cur.WriteRune(c)
		case '\'', '"':
			quote = c
			cur.WriteRune(c)
		case '|':
			if i+1 < len(runes) && runes[i+1] == '|' {
				flush()
				i++
				continue
			}
			flush()
		case ';', '\n':
			flush()
		case '&':
			if i+1 < len(runes) && runes[i+1] == '&' {
				flush()
				i++
				continue
			}
			cur.WriteRune(c)
		default:
			cur.WriteRune(c)
		}
	}
	flush()
	return out
}

func shellTokens(src string) []string {
	var words []string
	var cur strings.Builder
	var quote rune
	escaped := false
	inWord := false
	flush := func() {
		if inWord {
			words = append(words, cur.String())
			cur.Reset()
			inWord = false
		}
	}
	for _, c := range src {
		if escaped {
			cur.WriteRune(c)
			escaped = false
			inWord = true
			continue
		}
		if quote != 0 {
			if c == '\\' && quote == '"' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
				continue
			}
			cur.WriteRune(c)
			inWord = true
			continue
		}
		switch c {
		case '\\':
			escaped = true
			inWord = true
		case '\'', '"':
			quote = c
			inWord = true
		default:
			if unicode.IsSpace(c) {
				flush()
				continue
			}
			cur.WriteRune(c)
			inWord = true
		}
	}
	flush()
	return words
}
