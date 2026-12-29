package runstore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

type DomainExtension struct {
	ID       int64     `json:"id"`
	Project  int64     `json:"project_id"`
	Name     string    `json:"name"`
	Topic    string    `json:"topic"`
	Enabled  bool      `json:"enabled"`
	Revision int64     `json:"revision"`
	Created  time.Time `json:"created_at"`
}
type ExtensionEnvelope struct {
	EventID    string          `json:"event_id"`
	Topic      string          `json:"topic"`
	Schema     int             `json:"schema"`
	ObservedAt time.Time       `json:"observed_at"`
	ExpiresAt  time.Time       `json:"expires_at"`
	Payload    json.RawMessage `json:"payload"`
}
type ExtensionReceipt struct {
	ID     int64 `json:"id"`
	Replay bool  `json:"replay"`
}
type ExtensionEventRecord struct {
	ID                int64           `json:"id"`
	EventID           string          `json:"event_id"`
	Topic             string          `json:"topic"`
	ExtensionRevision int64           `json:"extension_revision"`
	ObservedAt        time.Time       `json:"observed_at"`
	ExpiresAt         time.Time       `json:"expires_at"`
	CreatedAt         time.Time       `json:"created_at"`
	Payload           json.RawMessage `json:"payload"`
	FireCount         int             `json:"fire_count"`
}

var (
	ErrExtensionToken    = errors.New("extension token required")
	ErrExtensionEnvelope = errors.New("invalid or expired extension event")
	ErrExtensionRate     = errors.New("extension rate limit")
	extensionTopic       = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,79}$`)
	extensionKey         = regexp.MustCompile(`^[a-zA-Z0-9_:.~-]{1,160}$`)
)

const extensionFields = "id,project_id,name,topic,enabled,revision,created_at"

func (e *DomainExtension) fields() []any {
	return []any{&e.ID, &e.Project, &e.Name, &e.Topic, &e.Enabled, &e.Revision, &e.Created}
}
func extensionSecret() (string, []byte) {
	b := make([]byte, 32)
	rand.Read(b)
	token := "ext_" + base64.RawURLEncoding.EncodeToString(b)
	h := sha256.Sum256([]byte(token))
	return token, h[:]
}

func (s *AegissStore) Extensions(ctx context.Context, p int64) ([]DomainExtension, error) {
	rows, err := s.pool.QueryContext(ctx, "SELECT "+extensionFields+" FROM public.domain_extensions WHERE project_id=$1 ORDER BY id", p)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DomainExtension{}
	for rows.Next() {
		var e DomainExtension
		if err = rows.Scan(e.fields()...); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ExtensionByToken resolves an active event source exclusively from its Bearer token.
func (s *AegissStore) ExtensionByToken(ctx context.Context, token string) (e DomainExtension, err error) {
	if len(token) != 47 || !strings.HasPrefix(token, "ext_") {
		return e, ErrExtensionToken
	}
	hash := sha256.Sum256([]byte(token))
	var stored []byte
	err = s.pool.QueryRowContext(ctx, "SELECT "+extensionFields+",token_hash FROM public.domain_extensions WHERE token_hash=$1 AND enabled", hash[:]).Scan(append(e.fields(), &stored)...)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && subtle.ConstantTimeCompare(hash[:], stored) != 1) {
		return DomainExtension{}, ErrExtensionToken
	}
	if err != nil {
		return DomainExtension{}, err
	}
	return e, nil
}

// ListExtensionEvents returns recent delivered events for a project-scoped extension.
func (s *AegissStore) ListExtensionEvents(ctx context.Context, p, id int64, limit int) ([]ExtensionEventRecord, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	var exists int64
	if err := s.pool.QueryRowContext(ctx, "SELECT id FROM public.domain_extensions WHERE project_id=$1 AND id=$2", p, id).Scan(&exists); err != nil {
		return nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT e.id, e.event_key, e.topic, e.extension_revision, e.observed_at, e.expires_at, e.created_at, e.payload,
       (SELECT count(*) FROM public.research_fires f WHERE f.project_id=e.project_id AND f.extension_event_id=e.id)
FROM public.extension_events e
WHERE e.project_id=$1 AND e.extension_id=$2
ORDER BY e.created_at DESC, e.id DESC
LIMIT $3`, p, id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ExtensionEventRecord{}
	for rows.Next() {
		var rec ExtensionEventRecord
		if err = rows.Scan(&rec.ID, &rec.EventID, &rec.Topic, &rec.ExtensionRevision, &rec.ObservedAt, &rec.ExpiresAt, &rec.CreatedAt, &rec.Payload, &rec.FireCount); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *AegissStore) CreateExtension(ctx context.Context, p int64, name, topic string) (e DomainExtension, token string, err error) {
	name = strings.TrimSpace(name)
	if len(name) == 0 || len(name) > 160 || strings.ContainsAny(name, "\r\n\x00") || !extensionTopic.MatchString(topic) {
		return e, "", ErrExtensionEnvelope
	}
	token, hash := extensionSecret()
	err = s.pool.QueryRowContext(ctx, `INSERT INTO public.domain_extensions(project_id,name,topic,token_hash) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING RETURNING `+extensionFields, p, name, topic, hash).Scan(e.fields()...)
	if errors.Is(err, sql.ErrNoRows) {
		return e, "", ErrAegissConflict
	}
	if err != nil {
		return e, "", err
	}
	return e, token, nil
}

func (s *AegissStore) ChangeExtension(ctx context.Context, p, id, revision int64, rotate bool) (e DomainExtension, token string, err error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return e, "", err
	}
	defer tx.Rollback()
	var hash []byte
	if rotate {
		token, hash = extensionSecret()
	}
	err = tx.QueryRowContext(ctx, `UPDATE public.domain_extensions SET token_hash=$4,enabled=$5,revision=revision+1 WHERE project_id=$1 AND id=$2 AND revision=$3 RETURNING `+extensionFields, p, id, revision, hash, rotate).Scan(e.fields()...)
	if errors.Is(err, sql.ErrNoRows) {
		return e, "", ErrAegissStale
	}
	if err != nil {
		return e, "", err
	}
	if !rotate {
		if _, err = tx.ExecContext(ctx, `UPDATE public.workbench_triggers SET enabled=false,revision=revision+1 WHERE project_id=$1 AND kind='event' AND (config->>'extension_id')::bigint=$2`, p, id); err != nil {
			return e, "", err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE public.research_fires f SET state='skipped',reason='extension_changed' FROM public.extension_events e WHERE f.extension_event_id=e.id AND e.project_id=$1 AND e.extension_id=$2 AND f.state='waiting'`, p, id)
	if err != nil {
		return e, "", err
	}
	return e, token, tx.Commit()
}

// DeleteExtension permanently removes an extension and its received events,
// pausing linked event triggers and detaching historical research_fires so
// derived tasks keep their provenance.
func (s *AegissStore) DeleteExtension(ctx context.Context, p, id, revision int64) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current int64
	err = tx.QueryRowContext(ctx, `SELECT revision FROM public.domain_extensions WHERE project_id=$1 AND id=$2 FOR UPDATE`, p, id).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return sql.ErrNoRows
	}
	if err != nil {
		return err
	}
	if current != revision {
		return ErrAegissStale
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.workbench_triggers
SET enabled=false, revision=revision+1
WHERE project_id=$1 AND kind='event' AND (config->>'extension_id')::bigint=$2`, p, id); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.research_fires f
SET extension_event_id=NULL,
    state=CASE WHEN f.state='waiting' THEN 'skipped' ELSE f.state END,
    reason=CASE WHEN f.state='waiting' THEN 'extension_deleted' ELSE f.reason END
FROM public.extension_events e
WHERE f.project_id=$1 AND f.extension_event_id=e.id AND e.project_id=$1 AND e.extension_id=$2`, p, id); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM public.domain_extensions WHERE project_id=$1 AND id=$2 AND revision=$3`, p, id, revision)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return ErrAegissStale
	}
	return tx.Commit()
}

// Bind project and topic exclusively to the authenticated registration.
// Delivery never accepts a task ID, a policy update or any tool instructions.
func (s *AegissStore) ReceiveExtensionEvent(ctx context.Context, id int64, token string, in ExtensionEnvelope, now time.Time) (out ExtensionReceipt, err error) {
	if len(token) != 47 || !strings.HasPrefix(token, "ext_") {
		return out, ErrExtensionToken
	}
	hash := sha256.Sum256([]byte(token))
	// Reject invalid tokens before acquiring a row lock on domain_extensions.
	var preStored []byte
	err = s.pool.QueryRowContext(ctx, "SELECT token_hash FROM public.domain_extensions WHERE id=$1 AND enabled", id).Scan(&preStored)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && subtle.ConstantTimeCompare(hash[:], preStored) != 1) {
		return out, ErrExtensionToken
	}
	if err != nil {
		return out, err
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	var e DomainExtension
	var stored []byte
	err = tx.QueryRowContext(ctx, "SELECT "+extensionFields+",token_hash FROM public.domain_extensions WHERE id=$1 AND enabled FOR UPDATE", id).Scan(append(e.fields(), &stored)...)
	if errors.Is(err, sql.ErrNoRows) || err == nil && subtle.ConstantTimeCompare(hash[:], stored) != 1 {
		return out, ErrExtensionToken
	}
	if err != nil {
		return out, err
	}
	var payload map[string]json.RawMessage
	if in.Schema != 1 || !extensionKey.MatchString(in.EventID) || in.Topic != e.Topic || len(in.Payload) > 16<<10 || json.Unmarshal(in.Payload, &payload) != nil || payload == nil {
		return out, ErrExtensionEnvelope
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return out, ErrExtensionEnvelope
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	var existing string
	err = tx.QueryRowContext(ctx, "SELECT id,digest FROM public.extension_events WHERE extension_id=$1 AND event_key=$2", id, in.EventID).Scan(&out.ID, &existing)
	if err == nil {
		if existing != digest {
			return out, ErrAegissConflict
		}
		out.Replay = true
		return out, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	if !in.ExpiresAt.After(now) || in.ObservedAt.After(now.Add(5*time.Second)) || !in.ExpiresAt.After(in.ObservedAt) || in.ExpiresAt.Sub(in.ObservedAt) > 24*time.Hour {
		return out, ErrExtensionEnvelope
	}
	var throttle bool
	if err = tx.QueryRowContext(ctx, `SELECT count(*)>=120 FROM public.extension_events WHERE extension_id=$1 AND created_at>$2`, id, now.Add(-time.Minute)).Scan(&throttle); err != nil {
		return out, err
	}
	if throttle {
		return out, ErrExtensionRate
	}
	err = tx.QueryRowContext(ctx, `INSERT INTO public.extension_events(project_id,extension_id,extension_revision,event_key,topic,observed_at,expires_at,payload,digest,created_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id`, e.Project, id, e.Revision, in.EventID, in.Topic, in.ObservedAt, in.ExpiresAt, in.Payload, digest, now).Scan(&out.ID)
	if err != nil {
		return out, err
	}
	if err = enqueueExtensionEvent(ctx, tx, e.Project, id, out.ID, e.Topic, now); err != nil {
		return out, err
	}
	return out, tx.Commit()
}
