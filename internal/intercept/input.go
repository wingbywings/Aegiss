package intercept

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

// Check names before decoding into maps or structs. Go struct fields use
// case-insensitive matching, whereas dynamic map keys are case sensitive.
func CheckJSON(raw []byte, check func(depth int, key string) (string, error)) error {
	bad := errors.New("invalid or ambiguous JSON")
	if !utf8.Valid(raw) {
		return bad
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var walk func(int) error
	walk = func(depth int) error {
		if depth > 128 {
			return bad
		}
		token, err := d.Token()
		if err != nil {
			return bad
		}
		if token != json.Delim('{') && token != json.Delim('[') {
			return nil
		}
		seen := map[string]bool{}
		for d.More() {
			if token == json.Delim('{') {
				k, err := d.Token()
				key, ok := k.(string)
				if err != nil || !ok {
					return bad
				}
				name, err := check(depth, key)
				if err != nil {
					return err
				}
				if seen[name] {
					return bad
				}
				seen[name] = true
			}
			if err := walk(depth + 1); err != nil {
				return err
			}
		}
		_, err = d.Token()
		if err != nil {
			return bad
		}
		return nil
	}
	if err := walk(0); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return bad
	}
	return nil
}

func CheckToolInput(tool string, raw []byte) error {
	var fields []string
	switch tool {
	case "Bash", "shell_open", "shell_send", "command", "script":
		fields = []string{"command", "text", "script", "code", "cmd", "timeout_ms", "run_in_background"}
	case "Read", "Write", "Edit", "MultiEdit", "WebFetch", "web_search":
		fields = []string{"file_path", "path", "content", "old_string", "new_string", "replace_all", "edits", "url", "query", "limit", "site", "time_range", "prompt", "offset"}
	case "ExecuteExtraTool":
		fields = []string{"tool_name", "params"}
	}
	return CheckJSON(raw, func(depth int, key string) (string, error) {
		if depth == 0 {
			for _, name := range fields {
				if key != name && strings.EqualFold(key, name) {
					return "", errors.New("noncanonical tool field")
				}
			}
		}
		return key, nil
	})
}
