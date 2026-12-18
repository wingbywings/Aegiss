package credential

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

var ErrSensitiveKey = errors.New("credential in JSON key")

// RedactArguments rejects rather than renaming sensitive keys. Renaming may
// collide with another key or change the operation presented for approval.
func RedactArguments(raw []byte, redact func(string) string) ([]byte, error) {
	return redactJSON(raw, redact, true)
}

// RedactJSONStrings protects the text values of a structured projection. The
// caller supplies its own fixed field names, not arbitrary imported keys.
func RedactJSONStrings(raw []byte, redact func(string) string) ([]byte, error) {
	return redactJSON(raw, redact, false)
}
func redactJSON(raw []byte, redact func(string) string, checkKeys bool) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var root any
	if err := decoder.Decode(&root); err != nil {
		return nil, err
	}
	if !errors.Is(decoder.Decode(new(any)), io.EOF) {
		return nil, errors.New("invalid structured redaction input")
	}
	value, err := redactValue(root, redact, checkKeys)
	if err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func redactValue(value any, redact func(string) string, checkKeys bool) (any, error) {
	switch item := value.(type) {
	case string:
		return redact(item), nil
	case []any:
		for i, entry := range item {
			v, err := redactValue(entry, redact, checkKeys)
			if err != nil {
				return nil, err
			}
			item[i] = v
		}
	case map[string]any:
		for key, entry := range item {
			if checkKeys && redact(key) != key {
				return nil, ErrSensitiveKey
			}
			v, err := redactValue(entry, redact, checkKeys)
			if err != nil {
				return nil, err
			}
			item[key] = v
		}
	}
	return value, nil
}
