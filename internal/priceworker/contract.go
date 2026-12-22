// Package priceworker defines the deliberately narrow operator-authorized
// trial. Neither executor gets a filesystem tool, task history or secrets.
package priceworker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/Autumn-27/norma/llm"
)

const (
	Native    = "native"
	Claude    = "claude-code"
	MaxOutput = 2048
	Timeout   = 60 * time.Second
	System    = `Return only a JSON array. For every input row, in input order, return {"id":"same-id","delta":signed_integer}. delta = after - before in minor currency units. Keep this exact key order. No markdown, explanations or additional keys.`
)

type Row struct {
	ID     string `json:"id"`
	Before *int64 `json:"before"`
	After  *int64 `json:"after"`
}
type Job struct {
	Backend  string `json:"backend"`
	Currency string `json:"currency"`
	Rows     []Row  `json:"rows"`
}

var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)
var currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)

func (j Job) Validate() error {
	if (j.Backend != Native && j.Backend != Claude) || len(j.Rows) < 1 || len(j.Rows) > 24 || !currencyPattern.MatchString(j.Currency) {
		return errors.New("invalid price comparison")
	}
	seen := map[string]bool{}
	for _, r := range j.Rows {
		if seen[r.ID] || !idPattern.MatchString(r.ID) || r.Before == nil || r.After == nil || *r.Before < 0 || *r.After < 0 || *r.Before > 1e12 || *r.After > 1e12 {
			return errors.New("invalid price row")
		}
		seen[r.ID] = true
	}
	return nil
}

func (j Job) Prompt() string {
	b, _ := json.Marshal(j.Rows)
	return j.Currency + " minor units: " + string(b)
}

// Report is rendered solely from trusted inputs. A free-form summary, extra
// field, forged receipt, duplicate key, missing zero or reordered row fails.
func (j Job) Report() ([]byte, []byte) {
	type change struct {
		ID    string `json:"id"`
		Delta int64  `json:"delta"`
	}
	changes := make([]change, 0, len(j.Rows))
	var b strings.Builder
	fmt.Fprintf(&b, "# Price comparison (%s, minor units)\n\n| ID | Before | After | Delta |\n| --- | ---: | ---: | ---: |\n", j.Currency)
	for _, r := range j.Rows {
		d := *r.After - *r.Before
		changes = append(changes, change{r.ID, d})
		fmt.Fprintf(&b, "| %s | %d | %d | %+d |\n", r.ID, *r.Before, *r.After, d)
	}
	expected, _ := json.Marshal(changes)
	return []byte(b.String()), expected
}
func (j Job) Verify(raw string) ([]byte, error) {
	if err := j.Validate(); err != nil {
		return nil, err
	}
	report, expected := j.Report()
	var b bytes.Buffer
	if len(raw) > 16384 || json.Compact(&b, []byte(raw)) != nil || !bytes.Equal(expected, b.Bytes()) {
		return nil, errors.New("local price verification failed")
	}
	return report, nil
}

type Result struct {
	Backend  string    `json:"backend"`
	Model    string    `json:"model"`
	Attempt  int64     `json:"attempt_id"`
	Elapsed  int64     `json:"elapsed_ms"`
	Calls    int       `json:"calls"`
	Usage    llm.Usage `json:"usage"`
	Cost     *int64    `json:"cost_micros"`
	Claimed  bool      `json:"claimed"`
	Verified bool      `json:"verified"`
	Delivery string    `json:"delivery,omitempty"`
	Receipt  int64     `json:"receipt_id,omitempty"`
	Fact     int64     `json:"fact_id,omitempty"`
}
