package settings

import (
	"crypto/sha256"
	"errors"
	"maps"
	"strconv"
)

const (
	webhookProject = "AEGISS_WEBHOOK_PROJECT"
	webhookToken   = "AEGISS_WEBHOOK_TOKEN"
)

var ErrWebhookReuse = errors.New("webhook_token_reused")
var ErrWebhookLocked = errors.New("webhook_locked")

type WebhookStatus struct {
	Set    bool `json:"set"`
	Locked bool `json:"locked"`
}

type WebhookEdit struct {
	Project int64  `json:"project_id,string"`
	Token   string `json:"token,omitempty"`
	Revoke  bool   `json:"revoke,omitempty"`
}

func legacyProject(v Values) int64 {
	id, err := strconv.ParseInt(v[webhookProject], 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

// WebhookHashes returns a new immutable routing table for each runtime generation.
// The old pair remains scoped to its original project. A deployment override
// must never make its token work in a second project.
func (d Document) WebhookHashes(v Values) map[int64][32]byte {
	hashes := maps.Clone(d.Webhooks)
	if hashes == nil {
		hashes = make(map[int64][32]byte)
	}
	if project := legacyProject(v); project > 0 && v[webhookToken] != "" {
		delete(hashes, project)
		if token := v[webhookToken]; len(token) >= 32 {
			digest := sha256.Sum256([]byte(token))
			for id, hash := range hashes {
				if hash == digest {
					delete(hashes, id)
				}
			}
			hashes[project] = digest
		}
	}
	return hashes
}

func (d Document) webhookStatus(v Values, managed bool) map[int64]WebhookStatus {
	status := make(map[int64]WebhookStatus)
	for id := range d.WebhookHashes(v) {
		status[id] = WebhookStatus{Set: true}
	}
	if id := legacyProject(v); managed && id > 0 {
		status[id] = WebhookStatus{Set: status[id].Set, Locked: true}
	}
	return status
}

func (d Document) PatchWebhook(host Values, edit WebhookEdit) (Document, error) {
	id := edit.Project
	if id <= 0 || edit.Revoke != (edit.Token == "") || !valid(Field{Key: webhookToken}, edit.Token) {
		return d, ErrInvalid
	}
	v, snapshot := d.Resolve(host)
	if snapshot.Webhooks[id].Locked {
		return d, ErrWebhookLocked
	}
	next := d
	next.Revision++
	next.Webhooks = maps.Clone(d.Webhooks)
	if next.Webhooks == nil {
		next.Webhooks = make(map[int64][32]byte)
	}
	if edit.Revoke {
		if !snapshot.Webhooks[id].Set {
			return d, ErrInvalid
		}
		delete(next.Webhooks, id)
	} else {
		hash := sha256.Sum256([]byte(edit.Token))
		if edit.Token == v[webhookToken] || edit.Token == d.Values[webhookToken] {
			return d, ErrWebhookReuse
		}
		for _, existing := range d.Webhooks {
			if existing == hash {
				return d, ErrWebhookReuse
			}
		}
		next.Webhooks[id] = hash
	}
	// Retire the old Web pair only when its own domain is explicitly edited.
	if legacyProject(v) == id {
		next.Values = maps.Clone(d.Values)
		delete(next.Values, webhookProject)
		delete(next.Values, webhookToken)
	}
	return next, nil
}
