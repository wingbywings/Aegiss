package llmrec

import "github.com/wingbywings/Aegiss/internal/credential"

// Snapshot is the redacted form to use at recording and export boundaries.
type Snapshot struct {
	Request  string    `json:"request"`
	Attempts []Attempt `json:"attempts"`
}

func (c *Capture) RedactedSnapshot(secrets ...*credential.Secret) Snapshot {
	result := Snapshot{Request: c.RawRequest(), Attempts: c.Attempts()}
	var patterns credential.Redactor
	for _, secret := range secrets {
		if secret != nil {
			patterns.Add(secret)
		}
	}
	redact := patterns.Build()
	result.Request = redact(result.Request)
	for i := range result.Attempts {
		result.Attempts[i].Body = redact(result.Attempts[i].Body)
	}
	return result
}
