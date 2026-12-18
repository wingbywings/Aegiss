// Package evolution defines portable, data-only capability candidates.
package evolution

import (
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/wingbywings/Aegiss/internal/capability"
)

var ErrInvalid = errors.New("invalid capability candidate")

type Workflow struct {
	Kind     string         `json:"kind"`
	Column   string         `json:"column,omitempty"`
	Contract capability.Ref `json:"contract,omitzero"`
}

type Draft struct {
	Kind      string    `json:"kind"`
	Key       string    `json:"key"`
	Title     string    `json:"title"`
	Statement string    `json:"statement,omitempty"`
	Workflow  *Workflow `json:"workflow,omitempty"`
}

func bounded(text string, max int) bool {
	return text != "" && len(text) <= max && utf8.ValidString(text) && !strings.ContainsRune(text, 0)
}
