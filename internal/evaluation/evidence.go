package evaluation

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
)

type Policy struct {
	Judge bool `json:"judge,omitempty"`
}

type File struct {
	ID            string `json:"id"`
	SHA256        string `json:"sha256"`
	Size          int64  `json:"size_bytes"`
	AttemptID     int64  `json:"attempt_id,string,omitempty"`
	Step          string `json:"step,omitempty"`
	SourceRun     int64  `json:"source_run_id,string,omitempty"`
	SourceAttempt int64  `json:"source_attempt_id,string,omitempty"`
}

type Check struct {
	Key    string `json:"key"`
	Passed bool   `json:"passed"`
	Reason string `json:"reason,omitempty"`
}

type Evidence struct {
	Version      int     `json:"version"`
	Project      int64   `json:"project_id,string"`
	Run          int64   `json:"run_id,string"`
	Generation   int64   `json:"generation"`
	TaskRevision int     `json:"task_revision"`
	Inputs       []File  `json:"inputs"`
	Artifacts    []File  `json:"artifacts"`
	Checks       []Check `json:"checks"`
}

func (e Evidence) Digest() (string, error) {
	raw, err := json.Marshal(e)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}

func (e Evidence) Passed() bool {
	if len(e.Checks) == 0 {
		return false
	}
	for _, check := range e.Checks {
		if !check.Passed {
			return false
		}
	}
	return true
}

type Verdict struct {
	Judge    string   `json:"judge"`
	Decision string   `json:"decision"`
	Cites    []string `json:"cites,omitempty"`
	Reason   string   `json:"reason"`
}

func (v Verdict) Valid(e Evidence) bool {
	if v.Decision != "pass" && v.Decision != "fail" && v.Decision != "inconclusive" {
		return false
	}
	if v.Reason == "" || len(v.Reason) > 3600 || len(v.Cites) > 16 || (v.Decision == "pass" && len(v.Cites) == 0) {
		return false
	}
	for _, id := range v.Cites {
		if !slices.ContainsFunc(e.Artifacts, func(f File) bool { return f.ID == id }) &&
			!slices.ContainsFunc(e.Inputs, func(f File) bool { return f.ID == id }) {
			return false
		}
	}
	return true
}

func JudgesPassed(required bool, verdicts []Verdict) bool {
	if !required {
		return true
	}
	if len(verdicts) == 0 {
		return false
	}
	for _, v := range verdicts {
		if v.Decision != "pass" {
			return false
		}
	}
	return true
}
