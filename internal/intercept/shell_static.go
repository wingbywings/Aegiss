// Package intercept provides pre-execution rule matching, pure-Go recursive
// static shell command analysis, and operator approval suspension hooks.
package intercept

import (
	"strings"
	"unicode"
)

// SplitShellCommands splits a shell command string into individual top-level
// command segments across pipes (|, |&), lists (;, &, &&, ||), and newlines,
// respecting single/double quotes and backslash escapes. Pure Go, zero external
// parser dependencies.
func SplitShellCommands(src string) []string {
	var cmds []string
	var cur strings.Builder
	var quote byte
	escaped := false
	parenDepth := 0
	braceDepth := 0

	flush := func() {
		s := strings.TrimSpace(cur.String())
		if s != "" {
			cmds = append(cmds, s)
		}
		cur.Reset()
	}

	for i := 0; i < len(src); i++ {
		c := src[i]
		if escaped {
			cur.WriteByte(c)
			escaped = false
			continue
		}
		if quote != 0 {
			if c == '\\' && quote == '"' {
				escaped = true
				cur.WriteByte(c)
				continue
			}
			if c == quote {
				quote = 0
			}
			cur.WriteByte(c)
			continue
		}
		switch c {
		case '\\':
			escaped = true
			cur.WriteByte(c)
		case '\'', '"':
			quote = c
			cur.WriteByte(c)
		case '(':
			parenDepth++
			cur.WriteByte(c)
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
			cur.WriteByte(c)
		case '{':
			if cur.Len() == 0 || unicode.IsSpace(rune(src[i-1])) {
				braceDepth++
			}
			cur.WriteByte(c)
		case '}':
			if braceDepth > 0 {
				braceDepth--
			}
			cur.WriteByte(c)
		case '#':
			if parenDepth == 0 && braceDepth == 0 && (cur.Len() == 0 || unicode.IsSpace(rune(src[i-1]))) {
				for i < len(src) && src[i] != '\n' {
					i++
				}
				flush()
			} else {
				cur.WriteByte(c)
			}
		case ';', '\n':
			if parenDepth == 0 && braceDepth == 0 {
				flush()
			} else {
				cur.WriteByte(c)
			}
		case '|', '&':
			if parenDepth == 0 && braceDepth == 0 {
				if i+1 < len(src) && (src[i+1] == c || (c == '|' && src[i+1] == '&')) {
					i++
				}
				flush()
			} else {
				cur.WriteByte(c)
			}
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return cmds
}

// AnalyzeShellCommands recursively expands top-level commands, $(...), backticks,
// subshells (...), brace blocks { ...; }, heredoc bodies, shell wrappers
// (sh/bash/zsh/dash -c, eval, sudo, env, timeout, xargs), inline script
// arguments (python -c, node/perl/ruby -e), and flags sed -i in-place writes.
func AnalyzeShellCommands(src string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}

	var walk func(text string, depth int)
	walk = func(text string, depth int) {
		if depth > 6 || strings.TrimSpace(text) == "" {
			return
		}
		// Extract heredoc bodies before line-splitting loses delimiters.
		for _, hd := range extractHeredocBodies(text) {
			add(hd)
			walk(hd, depth+1)
		}
		for _, seg := range SplitShellCommands(text) {
			add(seg)
			// Expand $(...) and `...` embedded inside segment.
			for _, sub := range extractSubstitutions(seg) {
				walk(sub, depth+1)
			}
			// Expand standalone (...) or { ... } groups.
			trimmed := strings.TrimSpace(seg)
			if len(trimmed) >= 2 && ((trimmed[0] == '(' && trimmed[len(trimmed)-1] == ')') ||
				(trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}')) {
				inner := strings.TrimSpace(trimmed[1 : len(trimmed)-1])
				walk(inner, depth+1)
			}
			// Inspect tokenized wrappers and inline scripts.
			toks := shellWords(seg)
			if len(toks) == 0 {
				continue
			}
			if nested := unwrapWrapper(toks); nested != "" {
				walk(nested, depth+1)
			}
			if sedNotice := detectSedInPlace(toks); sedNotice != "" {
				add(sedNotice)
			}
		}
	}
	walk(src, 0)
	return out
}

func extractSubstitutions(src string) []string {
	var out []string
	var quote byte
	escaped := false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote == '\'' {
			if c == '\'' {
				quote = 0
			}
			continue
		}
		if c == '"' {
			if quote == '"' {
				quote = 0
			} else {
				quote = '"'
			}
			continue
		}
		if c == '$' && i+1 < len(src) && src[i+1] == '(' {
			depth := 1
			j := i + 2
			var iq byte
			iesc := false
			for j < len(src) && depth > 0 {
				ch := src[j]
				if iesc {
					iesc = false
					j++
					continue
				}
				if ch == '\\' && iq != '\'' {
					iesc = true
					j++
					continue
				}
				if iq != 0 {
					if ch == iq {
						iq = 0
					}
					j++
					continue
				}
				if ch == '\'' || ch == '"' {
					iq = ch
				} else if ch == '(' {
					depth++
				} else if ch == ')' {
					depth--
				}
				j++
			}
			if depth == 0 && j > i+3 {
				out = append(out, src[i+2:j-1])
				i = j - 1
			}
			continue
		}
		if c == '`' {
			j := i + 1
			iesc := false
			for j < len(src) {
				if iesc {
					iesc = false
					j++
					continue
				}
				if src[j] == '\\' {
					iesc = true
					j++
					continue
				}
				if src[j] == '`' {
					break
				}
				j++
			}
			if j < len(src) && j > i+1 {
				out = append(out, src[i+1:j])
				i = j
			}
		}
	}
	return out
}

func extractHeredocBodies(src string) []string {
	lines := strings.Split(src, "\n")
	var bodies []string
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		idx := strings.Index(line, "<<")
		if idx < 0 || idx+2 >= len(line) {
			continue
		}
		rest := line[idx+2:]
		if strings.HasPrefix(rest, "<") {
			continue // here-string <<<
		}
		rest = strings.TrimLeft(rest, "- \t")
		if rest == "" {
			continue
		}
		delim := rest
		if sp := strings.IndexAny(delim, " \t;|&<>"); sp >= 0 {
			delim = delim[:sp]
		}
		delim = strings.Trim(delim, `"'`)
		if delim == "" {
			continue
		}
		var body strings.Builder
		for j := i + 1; j < len(lines); j++ {
			if strings.TrimSpace(lines[j]) == delim {
				if body.Len() > 0 {
					bodies = append(bodies, body.String())
				}
				i = j
				break
			}
			body.WriteString(lines[j])
			body.WriteByte('\n')
		}
	}
	return bodies
}

func shellWords(s string) []string {
	var words []string
	var cur strings.Builder
	var quote byte
	escaped := false
	inWord := false

	flush := func() {
		if inWord {
			words = append(words, cur.String())
			cur.Reset()
			inWord = false
		}
	}

	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			cur.WriteByte(c)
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
			cur.WriteByte(c)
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
		case ' ', '\t', '\r', '\n':
			flush()
		default:
			cur.WriteByte(c)
			inWord = true
		}
	}
	flush()
	return words
}

func baseCmd(tok string) string {
	if idx := strings.LastIndexByte(tok, '/'); idx >= 0 {
		tok = tok[idx+1:]
	}
	return strings.ToLower(tok)
}

func unwrapWrapper(toks []string) string {
	// Skip leading ENV=VAL assignments
	i := 0
	for i < len(toks) && strings.Contains(toks[i], "=") && !strings.HasPrefix(toks[i], "-") {
		i++
	}
	if i >= len(toks) {
		return ""
	}
	cmd := baseCmd(toks[i])
	rest := toks[i+1:]
	switch cmd {
	case "sudo":
		j := 0
		for j < len(rest) && strings.HasPrefix(rest[j], "-") {
			if (rest[j] == "-u" || rest[j] == "-g" || rest[j] == "-p" || rest[j] == "-h") && j+1 < len(rest) {
				j += 2
				continue
			}
			j++
		}
		if j < len(rest) {
			return strings.Join(rest[j:], " ")
		}
	case "env":
		j := 0
		for j < len(rest) {
			if strings.HasPrefix(rest[j], "-") || (strings.Contains(rest[j], "=") && !strings.HasPrefix(rest[j], "-")) {
				j++
				continue
			}
			break
		}
		if j < len(rest) {
			return strings.Join(rest[j:], " ")
		}
	case "timeout":
		j := 0
		for j < len(rest) && strings.HasPrefix(rest[j], "-") {
			if (rest[j] == "-s" || rest[j] == "-k") && j+1 < len(rest) {
				j += 2
				continue
			}
			j++
		}
		if j+1 < len(rest) { // skip duration arg
			return strings.Join(rest[j+1:], " ")
		}
	case "xargs":
		j := 0
		for j < len(rest) && strings.HasPrefix(rest[j], "-") {
			if (rest[j] == "-I" || rest[j] == "-n" || rest[j] == "-P" || rest[j] == "-d" || rest[j] == "-L") && j+1 < len(rest) {
				j += 2
				continue
			}
			j++
		}
		if j < len(rest) {
			return strings.Join(rest[j:], " ")
		}
	case "eval":
		if len(rest) > 0 {
			return strings.Join(rest, " ")
		}
	case "sh", "bash", "zsh", "dash", "ksh":
		for j := 0; j < len(rest)-1; j++ {
			if rest[j] == "-c" || rest[j] == "-lc" || rest[j] == "-ic" {
				return rest[j+1]
			}
		}
	case "python", "python3", "python2":
		for j := 0; j < len(rest)-1; j++ {
			if rest[j] == "-c" {
				return rest[j+1]
			}
		}
	case "node", "perl", "ruby":
		for j := 0; j < len(rest)-1; j++ {
			if rest[j] == "-e" {
				return rest[j+1]
			}
		}
	}
	return ""
}

func detectSedInPlace(toks []string) string {
	for i, tok := range toks {
		if baseCmd(tok) != "sed" {
			continue
		}
		for _, arg := range toks[i+1:] {
			if arg == "-i" || strings.HasPrefix(arg, "-i") || arg == "--in-place" || strings.HasPrefix(arg, "--in-place=") {
				return "sed_inplace " + strings.Join(toks[i+1:], " ")
			}
		}
	}
	return ""
}

// ExtractShellCommandSurface extracts command strings from Bash/shell tool JSON input.
func ExtractShellCommandSurface(toolName string, input []byte) string {
	cmds := ExtractToolStrings(toolName, input)
	return strings.Join(cmds, "\n")
}
