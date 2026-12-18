package runstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	SettingLLMRecording   = "llm_record_enabled"
	SettingLLMPoolEnabled = "llm_pool_enabled"
)

type LLMProfile struct {
	// Derived from the active configuration, never from the stored link alone.
	FromEnvironment  bool    `json:"from_environment,omitempty"`
	InstanceModelID  string  `json:"instance_model_id,omitempty"`
	ID               int64   `json:"id"`
	Name             string  `json:"name"`
	Format           string  `json:"format"`
	BaseURL          string  `json:"base_url,omitempty"`
	Proxy            string  `json:"proxy,omitempty"`
	Model            string  `json:"model"`
	APIKey           string  `json:"-"`
	APIKeyHint       string  `json:"api_key_hint,omitempty"`
	RatePerSecond    float64 `json:"rate_per_second"`
	RatePerMinute    float64 `json:"rate_per_minute"`
	ContextWindowK   int     `json:"context_window_k"`
	ThinkingType     string  `json:"thinking_type"`
	ReasoningEffort  string  `json:"reasoning_effort"`
	Disabled         bool    `json:"disabled"`
	IsDefault        bool    `json:"is_default"`
	Priority         int     `json:"priority"`
	PoolExclude      bool    `json:"pool_exclude"`
	Streaming        bool    `json:"streaming"`
	MaxTokens        int     `json:"max_tokens"`
	MaxTokensField   string  `json:"max_tokens_field"`
	SessionHeaderKey string  `json:"session_header_key"`
	Priced           bool    `json:"priced"`
	InputMicros      int64   `json:"input_micros"`
	OutputMicros     int64   `json:"output_micros"`
}

type LLMHealth struct {
	ProfileID int64      `json:"profile_id"`
	Fails     int        `json:"fails"`
	Trips     int        `json:"trips"`
	OpenUntil *time.Time `json:"open_until,omitempty"`
	LastError string     `json:"last_error"`
	LastAt    time.Time  `json:"last_at"`
}

var (
	ErrActiveLLMProfileDelete = errors.New("cannot delete the active LLM profile; activate another profile first")
	ErrLLMProfileNotFound     = errors.New("LLM profile not found")
)

const (
	profileCols    = `COALESCE(instance_model_id,''),id,name,format,COALESCE(base_url,''),COALESCE(proxy,''),model,COALESCE(api_key_hint,''),rate_per_second,rate_per_minute,context_window_k,COALESCE(reasoning_effort,''),disabled,is_default,priority,pool_exclude,COALESCE(thinking_type,''),COALESCE(streaming,true),COALESCE(max_tokens,0),COALESCE(max_tokens_field,''),COALESCE(session_header_key,''),input_micros,output_micros,priced`
	profileColsKey = `COALESCE(instance_model_id,''),id,name,format,COALESCE(base_url,''),COALESCE(proxy,''),model,COALESCE(api_key,''),rate_per_second,rate_per_minute,context_window_k,COALESCE(reasoning_effort,''),disabled,is_default,priority,pool_exclude,COALESCE(thinking_type,''),COALESCE(streaming,true),COALESCE(max_tokens,0),COALESCE(max_tokens_field,''),COALESCE(session_header_key,''),input_micros,output_micros,priced`
)

func scanLLMProfile(sc aegissScanner, into *string, p *LLMProfile) error {
	return sc.Scan(
		&p.InstanceModelID, &p.ID, &p.Name, &p.Format, &p.BaseURL, &p.Proxy, &p.Model, into,
		&p.RatePerSecond, &p.RatePerMinute, &p.ContextWindowK, &p.ReasoningEffort,
		&p.Disabled, &p.IsDefault, &p.Priority, &p.PoolExclude, &p.ThinkingType, &p.Streaming,
		&p.MaxTokens, &p.MaxTokensField, &p.SessionHeaderKey,
		&p.InputMicros, &p.OutputMicros, &p.Priced,
	)
}

func (s *AegissStore) GetSystemSetting(ctx context.Context, key string) (string, bool, error) {
	var val string
	err := s.pool.QueryRowContext(ctx, `SELECT value FROM public.system_settings WHERE key=$1`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return val, err == nil, err
}

func (s *AegissStore) SetSystemSetting(ctx context.Context, key, value string) error {
	_, err := s.pool.ExecContext(ctx, `
		INSERT INTO public.system_settings(key, value, updated_at)
		VALUES ($1, $2, now())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()
	`, key, value)
	return err
}

func (s *AegissStore) GetBoolSystemSetting(ctx context.Context, key string, fallback bool) bool {
	if s == nil {
		return fallback
	}
	raw, ok, err := s.GetSystemSetting(ctx, key)
	if err != nil || !ok {
		return fallback
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "on", "yes":
		return true
	case "0", "false", "off", "no":
		return false
	default:
		return fallback
	}
}

func (s *AegissStore) SetBoolSystemSetting(ctx context.Context, key string, enabled bool) error {
	val := "false"
	if enabled {
		val = "true"
	}
	return s.SetSystemSetting(ctx, key, val)
}

func (s *AegissStore) LLMPoolEnabled(ctx context.Context) bool {
	return s.GetBoolSystemSetting(ctx, SettingLLMPoolEnabled, true)
}

func (s *AegissStore) ListLLMProfiles(ctx context.Context) ([]*LLMProfile, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT `+profileCols+` FROM public.llm_profiles ORDER BY is_default DESC, priority DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*LLMProfile{}
	for rows.Next() {
		p := new(LLMProfile)
		if err := scanLLMProfile(rows, &p.APIKeyHint, p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *AegissStore) GetLLMProfile(ctx context.Context, id int64) (*LLMProfile, error) {
	p := new(LLMProfile)
	err := scanLLMProfile(s.pool.QueryRowContext(ctx, `SELECT `+profileColsKey+` FROM public.llm_profiles WHERE id=$1`, id), &p.APIKey, p)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p.APIKey, err = s.openSecretField("llm_profile.api_key", p.APIKey)
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (s *AegissStore) ActiveLLMProfile(ctx context.Context) (*LLMProfile, error) {
	p := new(LLMProfile)
	err := scanLLMProfile(s.pool.QueryRowContext(ctx, `SELECT `+profileColsKey+` FROM public.llm_profiles WHERE NOT disabled AND (is_default OR NOT pool_exclude) ORDER BY is_default DESC, priority DESC, id ASC LIMIT 1`), &p.APIKey, p)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p.APIKey, err = s.openSecretField("llm_profile.api_key", p.APIKey)
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (s *AegissStore) PoolLLMProfiles(ctx context.Context) ([]*LLMProfile, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT `+profileColsKey+` FROM public.llm_profiles
		WHERE NOT disabled AND (instance_model_id IS NOT NULL OR COALESCE(api_key,'') <> '') AND (is_default OR NOT pool_exclude)
		ORDER BY is_default DESC, priority DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*LLMProfile
	for rows.Next() {
		p := new(LLMProfile)
		if err := scanLLMProfile(rows, &p.APIKey, p); err != nil {
			return nil, err
		}
		if p.APIKey, err = s.openSecretField("llm_profile.api_key", p.APIKey); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *AegissStore) AllKeyedLLMProfiles(ctx context.Context) ([]*LLMProfile, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT `+profileColsKey+` FROM public.llm_profiles
		WHERE NOT disabled AND (instance_model_id IS NOT NULL OR COALESCE(api_key,'') <> '')
		ORDER BY is_default DESC, priority DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*LLMProfile
	for rows.Next() {
		p := new(LLMProfile)
		if err := scanLLMProfile(rows, &p.APIKey, p); err != nil {
			return nil, err
		}
		if p.APIKey, err = s.openSecretField("llm_profile.api_key", p.APIKey); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

var ErrLockedModel = errors.New("model_in_use_by_locked_role")

// Check the current versions again at write time, including changes from another admin.
func checkLockedModel(ctx context.Context, tx *sql.Tx, id int64, name, model string) error {
	var blocked bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM public.llm_profiles p
 JOIN public.global_role_models v ON v.model_locked AND v.model<>'' AND v.model IN (p.name,p.model)
 WHERE p.id=$1 AND v.model NOT IN ($2,$3))`, id, name, model).Scan(&blocked)
	if err != nil {
		return err
	}
	if blocked {
		return ErrLockedModel
	}
	return nil
}

func (s *AegissStore) SaveLLMProfile(ctx context.Context, p *LLMProfile) (int64, error) {
	return s.saveLLMProfile(ctx, p, false)
}

// SaveLLMConnection leaves ordering to the list editor. Older API clients
// that explicitly supply a priority can still use SaveLLMProfile.
func (s *AegissStore) SaveLLMConnection(ctx context.Context, p *LLMProfile) (int64, error) {
	return s.saveLLMProfile(ctx, p, true)
}

func (s *AegissStore) saveLLMProfile(ctx context.Context, p *LLMProfile, keepOrder bool) (int64, error) {
	hint := p.APIKeyHint
	if len(p.APIKey) >= 4 {
		hint = "…" + p.APIKey[len(p.APIKey)-4:]
	}
	storedKey, err := s.sealSecretField("llm_profile.api_key", p.APIKey)
	if err != nil {
		return 0, err
	}
	priced := p.Priced || p.InputMicros > 0 || p.OutputMicros > 0
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	if keepOrder && p.ID != 0 {
		p.IsDefault = false
		err := tx.QueryRowContext(ctx, `SELECT priority FROM public.llm_profiles WHERE id=$1 FOR UPDATE`, p.ID).Scan(&p.Priority)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrLLMProfileNotFound
		}
		if err != nil {
			return 0, err
		}
	}
	if p.ID == 0 {
		if _, err := tx.ExecContext(ctx, `LOCK TABLE public.llm_profiles IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return 0, err
		}
	}
	if p.IsDefault {
		if _, err := tx.ExecContext(ctx, `UPDATE public.llm_profiles SET is_default=false WHERE is_default`); err != nil {
			return 0, err
		}
	}
	if p.ID == 0 {
		var count, last int
		if err := tx.QueryRowContext(ctx, `SELECT count(*), COALESCE(min(priority),0) FROM public.llm_profiles`).Scan(&count, &last); err != nil {
			return 0, err
		}
		if keepOrder {
			p.Priority = max(-2147483648, last-1)
		}
		if count == 0 {
			p.IsDefault = true
			p.PoolExclude = false
		}
		var id int64
		err := tx.QueryRowContext(ctx, `
			INSERT INTO public.llm_profiles(
				name,format,base_url,proxy,model,api_key,api_key_hint,
				rate_per_second,rate_per_minute,context_window_k,reasoning_effort,
				is_default,priority,pool_exclude,thinking_type,streaming,
				max_tokens,max_tokens_field,session_header_key,
				input_micros,output_micros,priced
			) VALUES (
				$1,$2,NULLIF($3,''),NULLIF($4,''),$5,NULLIF($6,''),NULLIF($7,''),
				$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22
			) RETURNING id`,
			p.Name, p.Format, p.BaseURL, p.Proxy, p.Model, storedKey, hint,
			p.RatePerSecond, p.RatePerMinute, p.ContextWindowK, p.ReasoningEffort,
			p.IsDefault, p.Priority, p.PoolExclude, p.ThinkingType, p.Streaming,
			p.MaxTokens, p.MaxTokensField, p.SessionHeaderKey,
			p.InputMicros, p.OutputMicros,
			priced,
		).Scan(&id)
		if err != nil {
			return 0, err
		}
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		p.ID = id
		return id, nil
	}

	if err := checkLockedModel(ctx, tx, p.ID, p.Name, p.Model); err != nil {
		return 0, err
	}
	var res sql.Result
	if p.APIKey == "" {
		res, err = tx.ExecContext(ctx, `
			UPDATE public.llm_profiles SET
				name=$1,format=$2,base_url=NULLIF($3,''),proxy=NULLIF($4,''),model=$5,
				rate_per_second=$6,rate_per_minute=$7,context_window_k=$8,reasoning_effort=$9,
				is_default=CASE WHEN $10 THEN true ELSE is_default END,
				priority=$11,pool_exclude=$12,thinking_type=$13,streaming=$14,
				max_tokens=$15,max_tokens_field=$16,session_header_key=$17,
				input_micros=$18,output_micros=$19,priced=$21,
				updated_at=now()
			WHERE id=$20 AND instance_model_id IS NULL`,
			p.Name, p.Format, p.BaseURL, p.Proxy, p.Model,
			p.RatePerSecond, p.RatePerMinute, p.ContextWindowK, p.ReasoningEffort,
			p.IsDefault, p.Priority, p.PoolExclude, p.ThinkingType, p.Streaming,
			p.MaxTokens, p.MaxTokensField, p.SessionHeaderKey,
			p.InputMicros, p.OutputMicros,
			p.ID, priced,
		)
	} else {
		res, err = tx.ExecContext(ctx, `
			UPDATE public.llm_profiles SET
				name=$1,format=$2,base_url=NULLIF($3,''),proxy=NULLIF($4,''),model=$5,
				api_key=$6,api_key_hint=$7,
				rate_per_second=$8,rate_per_minute=$9,context_window_k=$10,reasoning_effort=$11,
				is_default=CASE WHEN $12 THEN true ELSE is_default END,
				priority=$13,pool_exclude=$14,thinking_type=$15,streaming=$16,
				max_tokens=$17,max_tokens_field=$18,session_header_key=$19,
				input_micros=$20,output_micros=$21,priced=$23,
				updated_at=now()
			WHERE id=$22 AND instance_model_id IS NULL`,
			p.Name, p.Format, p.BaseURL, p.Proxy, p.Model,
			storedKey, hint,
			p.RatePerSecond, p.RatePerMinute, p.ContextWindowK, p.ReasoningEffort,
			p.IsDefault, p.Priority, p.PoolExclude, p.ThinkingType, p.Streaming,
			p.MaxTokens, p.MaxTokensField, p.SessionHeaderKey,
			p.InputMicros, p.OutputMicros,
			p.ID, priced,
		)
	}
	if err != nil {
		return 0, err
	}
	if rows, _ := res.RowsAffected(); rows == 0 {
		return 0, ErrLLMProfileNotFound
	}
	return p.ID, tx.Commit()
}

func (s *AegissStore) ActivateLLMProfile(ctx context.Context, id int64) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE public.llm_profiles SET is_default=false WHERE is_default`); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE public.llm_profiles SET is_default=true,pool_exclude=false, updated_at=now() WHERE id=$1 AND NOT disabled`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrLLMProfileNotFound
	}
	return tx.Commit()
}

func (s *AegissStore) DeleteLLMProfile(ctx context.Context, id int64) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var isDefault bool
	err = tx.QueryRowContext(ctx, `SELECT is_default FROM public.llm_profiles WHERE id=$1 FOR UPDATE`, id).Scan(&isDefault)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrLLMProfileNotFound
	}
	if err != nil {
		return err
	}
	if isDefault {
		return ErrActiveLLMProfileDelete
	}
	if err := checkLockedModel(ctx, tx, id, "", ""); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM public.llm_profiles WHERE id=$1`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *AegissStore) LoadLLMHealth(ctx context.Context) ([]LLMHealth, error) {
	rows, err := s.pool.QueryContext(ctx, `
		SELECT profile_id, fails, trips, open_until, COALESCE(last_error,''), last_at
		FROM public.llm_profile_health
		WHERE open_until IS NOT NULL AND open_until > now()
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LLMHealth
	for rows.Next() {
		var h LLMHealth
		if err := rows.Scan(&h.ProfileID, &h.Fails, &h.Trips, &h.OpenUntil, &h.LastError, &h.LastAt); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *AegissStore) SaveLLMHealth(ctx context.Context, h LLMHealth) error {
	_, err := s.pool.ExecContext(ctx, `
		INSERT INTO public.llm_profile_health(profile_id, fails, trips, open_until, last_error, last_at)
		VALUES ($1,$2,$3,$4,$5,now())
		ON CONFLICT (profile_id) DO UPDATE SET
			fails=EXCLUDED.fails, trips=EXCLUDED.trips, open_until=EXCLUDED.open_until,
			last_error=EXCLUDED.last_error, last_at=now()
	`, h.ProfileID, h.Fails, h.Trips, h.OpenUntil, h.LastError)
	return err
}

func (s *AegissStore) ClearLLMHealth(ctx context.Context, profileID int64) error {
	_, err := s.pool.ExecContext(ctx, `DELETE FROM public.llm_profile_health WHERE profile_id=$1`, profileID)
	return err
}

var ErrModelConflict = errors.New("model name or endpoint already in pool")

// LinkInstanceModels imports the configured chain atomically. Repeating an
// import leaves existing links, priorities and the pool default untouched.
func (s *AegissStore) LinkInstanceModels(ctx context.Context, profiles []LLMProfile) (int, error) {
	return s.syncInstanceModels(ctx, profiles, false, nil, nil)
}

// LinkedModelSettings contains only pool-level controls. The endpoint and
// credentials always come from the same resolved settings generation.
type LinkedModelSettings struct {
	ID              int64   `json:"id"`
	InstanceModelID string  `json:"instance_model_id"`
	Name            string  `json:"name"`
	Priority        *int32  `json:"priority,omitempty"`
	PoolExclude     bool    `json:"pool_exclude"`
	Streaming       bool    `json:"streaming"`
	RatePerSecond   float64 `json:"rate_per_second"`
	RatePerMinute   float64 `json:"rate_per_minute"`
	ContextWindowK  int32   `json:"context_window_k"`
	MaxTokens       int32   `json:"max_tokens"`
}

// SyncInstanceModels registers enabled connections before serving a new
// configuration. Preserve profile IDs, existing defaults and user routing.
func (s *AegissStore) SyncInstanceModels(ctx context.Context, profiles []LLMProfile, edit *LinkedModelSettings, persist func() error) error {
	_, err := s.syncInstanceModels(ctx, profiles, true, edit, persist)
	return err
}

func (s *AegissStore) syncInstanceModels(ctx context.Context, profiles []LLMProfile, automatic bool, edit *LinkedModelSettings, persist func() error) (int, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `LOCK TABLE public.llm_profiles IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return 0, err
	}
	var count, priority int
	if err = tx.QueryRowContext(ctx, `SELECT count(*),COALESCE(min(priority),0) FROM public.llm_profiles`).Scan(&count, &priority); err != nil {
		return 0, err
	}
	added := 0
	edited := false
	for _, p := range profiles {
		if edit != nil && edit.InstanceModelID == p.InstanceModelID {
			if err := updateLinkedModel(ctx, tx, p, *edit); err != nil {
				return 0, err
			}
			edited = true
		}
		var linked, conflict bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.llm_profiles WHERE instance_model_id=$1),
    EXISTS(SELECT 1 FROM public.llm_profiles WHERE name=$2 OR (format=$3 AND model=$4 AND rtrim(COALESCE(base_url,''),'/')=rtrim($5,'/')))`, p.InstanceModelID, p.Name, p.Format, p.Model, p.BaseURL).Scan(&linked, &conflict); err != nil {
			return 0, err
		}
		if linked {
			if _, err = tx.ExecContext(ctx, `UPDATE public.llm_profiles SET model=$2,format=$3
				WHERE instance_model_id=$1 AND (model<>$2 OR format<>$3)`, p.InstanceModelID, p.Model, p.Format); err != nil {
				return 0, err
			}
			continue
		}
		if conflict && !automatic {
			return 0, ErrModelConflict
		}
		// A deployed connection may share an upstream ID with an existing
		// Web profile. Never replace that profile or its credentials.
		name := p.Name
		for n := 1; conflict; n++ {
			name = fmt.Sprintf("%s (%s)", p.Name, p.InstanceModelID)
			if n > 1 {
				name = fmt.Sprintf("%s #%d", name, n)
			}
			if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.llm_profiles WHERE name=$1)`, name).Scan(&conflict); err != nil {
				return 0, err
			}
		}
		if priority > -2147483648 {
			priority--
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO public.llm_profiles(instance_model_id,name,format,model,is_default,priority,pool_exclude)
      VALUES($1,$2,$3,$4,$5,$6,$7)`, p.InstanceModelID, name, p.Format, p.Model, count+added == 0 && !p.PoolExclude, priority, p.PoolExclude); err != nil {
			return 0, err
		}
		added++
	}
	if edit != nil && !edited {
		return 0, ErrLLMProfileNotFound
	}
	if persist != nil {
		if err := persist(); err != nil {
			return 0, err
		}
	}
	return added, tx.Commit()
}

func updateLinkedModel(ctx context.Context, tx *sql.Tx, p LLMProfile, edit LinkedModelSettings) error {
	edit.Name = strings.TrimSpace(edit.Name)
	if edit.Name == "" || edit.RatePerSecond < 0 || edit.RatePerMinute < 0 || edit.MaxTokens < 0 || edit.ContextWindowK < 0 {
		return ErrModelConflict
	}
	var duplicate bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.llm_profiles WHERE name=$1 AND id<>$2)`, edit.Name, edit.ID).Scan(&duplicate); err != nil {
		return err
	}
	if duplicate {
		return ErrModelConflict
	}
	if err := checkLockedModel(ctx, tx, edit.ID, edit.Name, p.Model); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE public.llm_profiles SET name=$3, priority=COALESCE($4,priority),
		pool_exclude=$5 AND NOT is_default, streaming=$6, rate_per_second=$7, rate_per_minute=$8,
		context_window_k=$9, max_tokens=$10, updated_at=now()
		WHERE id=$1 AND instance_model_id=$2`, edit.ID, p.InstanceModelID, edit.Name, edit.Priority, edit.PoolExclude,
		edit.Streaming, edit.RatePerSecond, edit.RatePerMinute, edit.ContextWindowK, edit.MaxTokens)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrLLMProfileNotFound
	}
	return nil
}

func (s *AegissStore) SetLLMRoute(ctx context.Context, id int64, priority int, excluded bool) error {
	res, err := s.pool.ExecContext(ctx, `UPDATE public.llm_profiles SET priority=$2,pool_exclude=$3 AND NOT is_default,updated_at=now() WHERE id=$1`, id, priority, excluded)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrLLMProfileNotFound
	}
	return nil
}

type ModelBinding struct {
	Role   string `json:"role"`
	Model  string `json:"model"`
	Locked bool   `json:"locked"`
}

func (s *AegissStore) ModelBindings(ctx context.Context) ([]ModelBinding, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT role_key,model,model_locked FROM public.global_role_models WHERE model<>'' ORDER BY role_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []ModelBinding{}
	for rows.Next() {
		var b ModelBinding
		if err := rows.Scan(&b.Role, &b.Model, &b.Locked); err != nil {
			return nil, err
		}
		result = append(result, b)
	}
	return result, rows.Err()
}

// Update all reordered fallbacks together, checking the priorities the editor saw.
type RouteChange struct {
	ID   int64 `json:"id"`
	From int32 `json:"from"`
	To   int32 `json:"to"`
}

func (s *AegissStore) ReorderModels(ctx context.Context, changes []RouteChange) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, c := range changes {
		res, err := tx.ExecContext(ctx, `UPDATE public.llm_profiles SET priority=$3,updated_at=now()
 WHERE id=$1 AND priority=$2 AND NOT is_default AND NOT pool_exclude`, c.ID, c.From, c.To)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrAegissStale
		}
	}
	return tx.Commit()
}

func (s *AegissStore) SetLLMDisabled(ctx context.Context, id int64, disabled bool) error {
	res, err := s.pool.ExecContext(ctx, `UPDATE public.llm_profiles SET disabled=$2,updated_at=now() WHERE id=$1`, id, disabled)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrLLMProfileNotFound
	}
	return nil
}

// SetLLMOrder replaces the complete automatic chain, including its primary.
// Manual-only profiles are outside the list. Disabled profiles retain a slot.
func (s *AegissStore) SetLLMOrder(ctx context.Context, before, order []int64) error {
	if len(order) == 0 || len(order) != len(before) {
		return ErrAegissStale
	}
	oldIDs, newIDs := slices.Clone(before), slices.Clone(order)
	slices.Sort(oldIDs)
	slices.Sort(newIDs)
	if !slices.Equal(oldIDs, newIDs) {
		return ErrAegissStale
	}

	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `LOCK TABLE public.llm_profiles IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return err
	}
	var matches bool
	if err = tx.QueryRowContext(ctx, `SELECT ARRAY(
        SELECT id FROM public.llm_profiles WHERE is_default OR NOT pool_exclude
        ORDER BY is_default DESC, priority DESC, id ASC
    ) = $1::bigint[]`, before).Scan(&matches); err != nil {
		return err
	}
	if !matches {
		return ErrAegissStale
	}

	// Release the old primary first to respect the partial unique index.
	if _, err = tx.ExecContext(ctx, `UPDATE public.llm_profiles SET is_default=false WHERE is_default`); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.llm_profiles p
      SET is_default=(chain.pos=1), priority=1-chain.pos, pool_exclude=false, updated_at=now()
      FROM unnest($1::bigint[]) WITH ORDINALITY AS chain(id,pos)
      WHERE p.id=chain.id`, order); err != nil {
		return err
	}
	return tx.Commit()
}
