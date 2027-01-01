package runstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/wingbywings/Aegiss/internal/artifactgit"
	"github.com/wingbywings/Aegiss/internal/credential"
	dt "github.com/wingbywings/Aegiss/internal/domaintransfer"
)

// Columns, table names, and predicates are local constants. Package data can
// never choose the SQL projection, a database ID, or a destination directory.
type transferTable struct {
	name, fields, filter string
}

const taskFilter = "exploration_id IN (SELECT id FROM public.explorations WHERE project_id=$1)"
const projectFilter = "project_id=$1"

var transferTables = []transferTable{
	{"domain_profiles", "description,goal,rules", projectFilter},
	{"chat_agents", "agent_key,name,prompt", projectFilter},
	{"conversations", "id,agent_key,agent_kind,agent_name,agent_prompt,title,pinned_at,created_at,updated_at", projectFilter},
	{"conversation_activities", "id,conversation_id,worker,kind,summary,detail,created_at", "conversation_id IN (SELECT id FROM public.conversations WHERE project_id=$1) AND kind IN ('user','text','assistant')"},
	{"explorations", "id,description,goal,status,round_no,summary,max_workers,created_at,updated_at,output_locale,revision,dependencies,artifact_imports,handoff,turbo_mode,restricted_writes", projectFilter},
	{"exploration_nodes", "id,exploration_id,kind,payload,priority,state,origin,blocked_reason,created_at,updated_at,completed_at,revision", taskFilter},
	{"exploration_edges", "exploration_id,src_id,dst_id,rel,created_at", taskFilter},
	{"task_constraints", "id,exploration_id,mode,rule,created_at", taskFilter},
	{"domain_artifacts", "id,source_task,source_path,name,summary,version,digest,created_at,body,is_material,kind", projectFilter + " AND withdrawn_at IS NULL AND kind IN ('file','material')"},
	{"domain_references", "exploration_id,artifact_id,created_at", projectFilter + " AND unpinned_at IS NULL"},
	{"exploration_deliveries", "exploration_id,revision,goal_id,fact_id,name,digest,created_at", taskFilter},
	{"task_activities", "id,exploration_id,worker,kind,summary,detail,created_at", taskFilter + " AND kind IN ('attachments','report_index','user','text','assistant')"},
	{"workbench_triggers", "id,root_id,kind,revision,config,created_at", projectFilter},
	{"research_fires", "id,plan_revision,config,slot,event_key,state,reason,exploration_id,created_at,trigger_id,source_execution_id,exploration_revision,in_place,frozen_input", projectFilter + " AND state IN ('started','skipped','merged') AND trigger_id IS NOT NULL"},
	{"exploration_revisions", "exploration_id,revision,goal,description,inputs,constraints,created_at,run_archived,run_fire_id,status,summary,handoff,trigger_reason,started_at,finished_at", taskFilter},
	{"knowledge_entities", "id,kind,label,canonical", projectFilter},
	{"knowledge_versions", "id,prior,version,subject_id,object_id,predicate,category,body,applies,evidence,expires_at,source_task,source_node,artifact_id,state,created_at,decided_at,aliases,object_aliases,scope,starts_at,extraction_sources,distinct_names,object_distinct_names", projectFilter},
}

func (s *AegissStore) TransferPins(ctx context.Context, project int64, pin *dt.Pin, keep bool) ([]dt.Pin, error) {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	q := "SELECT transfer_pins FROM public.projects WHERE id=$1"
	if pin != nil {
		q += " FOR UPDATE"
	}
	var raw []byte
	if err = tx.QueryRowContext(ctx, q, project).Scan(&raw); err != nil {
		return nil, err
	}
	var pins []dt.Pin
	if err = json.Unmarshal(raw, &pins); err != nil {
		return nil, err
	}
	if pin == nil {
		return pins, nil
	}
	if !pin.Valid() {
		return nil, dt.ErrInvalid
	}
	if keep {
		var ok bool
		err = tx.QueryRowContext(ctx, `SELECT CASE $1::text WHEN 'project' THEN $2::bigint=$3
 WHEN 'exploration' THEN EXISTS(SELECT FROM public.explorations WHERE project_id=$2 AND id=$3)
 WHEN 'conversation' THEN EXISTS(SELECT FROM public.conversations WHERE project_id=$2 AND id=$3) ELSE false END`, pin.Scope, project, pin.Owner).Scan(&ok)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, dt.ErrInvalid
		}
		if !slices.Contains(pins, *pin) {
			pins = append(pins, *pin)
		}
	} else {
		pins = slices.DeleteFunc(pins, func(p dt.Pin) bool { return p == *pin })
	}
	if len(pins) > 4096 {
		return nil, dt.ErrLimit
	}
	raw, _ = json.Marshal(pins)
	if _, err = tx.ExecContext(ctx, "UPDATE public.projects SET transfer_pins=$2 WHERE id=$1", project, raw); err != nil {
		return nil, err
	}
	return pins, tx.Commit()
}

func decodeTransfer(raw []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	return d.Decode(v)
}
func transferObject(v any) dt.Row { o, _ := v.(dt.Row); return o }
func transferArray(v any) []any   { a, _ := v.([]any); return a }
func transferJSON(v any) string   { b, _ := json.Marshal(v); return string(b) }

func transferInputs(r dt.Row, add func(string, int64)) {
	for _, x := range transferArray(r["dependencies"]) {
		dep := transferObject(x)
		add(dt.Text(dep["workspace_path"]), dt.ID(dep["artifact_id"]))
	}
	for k, p := range transferObject(r["artifact_imports"]) {
		id, _ := strconv.ParseInt(k, 10, 64)
		add(dt.Text(p), id)
	}
}
func selectTransferPaths(m *dt.Manifest, s *dt.Selection, allowed map[int64]bool) error {
	for table, rows := range m.Rows {
		for _, r := range rows {
			task := dt.ID(r["exploration_id"])
			if table == "explorations" {
				task = dt.ID(r["id"])
			}
			if table == "domain_artifacts" {
				task = dt.ID(r["source_task"])
			}
			add := func(name string, artifact int64) {
				if artifact != 0 && !allowed[artifact] {
					// A working copy can have changed since the original was
					// withdrawn. Block its recorded destination even if pinned.
					s.Blocked[dt.Pin{Scope: "exploration", Owner: task, Path: name}] = true
					m.Warn("unavailable_reference")
					return
				}
				if name == "" || task <= 0 {
					return
				}
				p := dt.Pin{Scope: "exploration", Owner: task, Path: name}
				if _, ok := s.Required[p]; !ok {
					s.Required[p] = false
				}
			}
			switch table {
			case "explorations":
				transferInputs(r, add)
			case "exploration_revisions":
				transferInputs(transferObject(r["inputs"]), add)
			case "exploration_nodes":
				a := transferObject(transferObject(r["payload"])["acceptance"])
				add(dt.Text(a["file"]), dt.ID(a["artifact_id"]))
			case "task_activities":
				switch r["kind"] {
				case "attachments":
					var files []TaskFile
					if json.Unmarshal([]byte(dt.Text(r["detail"])), &files) != nil {
						return dt.ErrInvalid
					}
					for _, f := range files {
						add(f.Path, f.ArtifactID)
						if f.TextPath != "" {
							add(f.TextPath, f.ArtifactID)
						}
					}
				case "report_index":
					var report TaskReport
					if json.Unmarshal([]byte(dt.Text(r["detail"])), &report) != nil {
						return dt.ErrInvalid
					}
					add(report.Name, report.Version)
				}
			case "domain_artifacts", "exploration_deliveries":
				name := dt.Text(r["name"])
				if table == "domain_artifacts" {
					name = dt.Text(r["source_path"])
				}
				if task > 0 {
					s.Required[dt.Pin{Scope: "exploration", Owner: task, Path: name}] = true
				}
			}
		}
	}
	return nil
}

// ExportDomain reads only explicitly selected data from one read-only snapshot.
// File copying is done after releasing the database transaction.
func (s *AegissStore) ExportDomain(ctx context.Context, project int64, vault *credential.Vault, w *dt.Writer, dir string, sandbox bool, busy func(dt.Owner) bool) (*dt.Manifest, error) {
	tx, err := s.pool.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	redact, err := projectTextRedactorTx(ctx, tx, vault, project)
	if err != nil {
		return nil, err
	}
	m := &dt.Manifest{Project: project, Rows: map[string][]dt.Row{}}
	sel := dt.NewSelection()
	var pins []byte
	if err = tx.QueryRowContext(ctx, "SELECT name,transfer_pins FROM public.projects WHERE id=$1", project).Scan(&m.Name, &pins); err != nil {
		return nil, err
	}
	clean := func(s string) string {
		if artifactgit.SensitiveContent([]byte(s)) {
			return "[redacted]"
		}
		return redact(s)
	}
	m.Name = clean(m.Name)
	if err = json.Unmarshal(pins, &m.Pins); err != nil {
		return nil, err
	}
	// Exclude all aliases of protected content, even active versions.
	denied, err := tx.QueryContext(ctx, `SELECT a.digest,a.source_task,a.source_path FROM public.domain_artifacts a
 WHERE a.project_id=$1 AND (a.withdrawn_at IS NOT NULL OR a.kind='wallet' OR EXISTS
 (SELECT FROM public.domain_artifact_history h WHERE h.project_id=$1 AND h.artifact_id=a.id AND h.excluded IN ('sensitive-content','sensitive-metadata')))`, project)
	if err != nil {
		return nil, err
	}
	for denied.Next() {
		var hash, path string
		var task sql.NullInt64
		if err = denied.Scan(&hash, &task, &path); err != nil {
			denied.Close()
			return nil, err
		}
		sel.Forbidden[hash] = true
		p := dt.Pin{Scope: "project", Owner: project, Path: path}
		if task.Valid {
			p.Scope = "exploration"
			p.Owner = task.Int64
		}
		sel.Blocked[p] = true
		m.Warn("protected")
	}
	if err = denied.Err(); err != nil {
		return nil, err
	}
	bytesRead := 0
	var expanded int64
	for _, t := range transferTables {
		fields := t.fields
		if t.name == "research_fires" {
			// Archived runs can differ from the current task. Keep only mode
			// flags, never the event payload, prompts or execution context.
			fields = strings.TrimSuffix(fields, ",frozen_input") + `,
				CASE WHEN frozen_input IS NOT NULL THEN jsonb_strip_nulls(jsonb_build_object(
					'turbo_mode',frozen_input->'turbo_mode',
					'restricted_writes',frozen_input->'restricted_writes')) END AS frozen_input`
		}
		binary := t.name == "domain_artifacts" || t.name == "exploration_deliveries"
		q := "SELECT to_jsonb(q) FROM (SELECT " + fields + " FROM public." + t.name + " WHERE " + t.filter
		if strings.HasPrefix(fields, "id,") {
			q += " ORDER BY id"
		}
		q += ") q"
		if binary {
			q = "SELECT (SELECT to_jsonb(q) FROM (SELECT " + fields + ") q),content FROM public." + t.name + " WHERE " + t.filter
			if t.name == "domain_artifacts" {
				q += " ORDER BY id"
			}
		}
		rows, err := tx.QueryContext(ctx, q, project)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var raw, data []byte
			if binary {
				err = rows.Scan(&raw, &data)
			} else {
				err = rows.Scan(&raw)
			}
			if err != nil {
				rows.Close()
				return nil, err
			}
			bytesRead += len(raw)
			if bytesRead > dt.MaxManifest {
				rows.Close()
				return nil, dt.ErrLimit
			}
			var r dt.Row
			raw, err = credential.RedactArguments(raw, clean)
			if err != nil || decodeTransfer(raw, &r) != nil {
				rows.Close()
				return nil, dt.ErrInvalid
			}
			if t.name == "task_activities" && (r["kind"] == "attachments" || r["kind"] == "report_index") && r["detail"] == "[redacted]" {
				m.Warn("protected")
				continue
			}
			if t.name == "explorations" && r["status"] == "open" {
				rows.Close()
				return nil, dt.ErrBusy
			}
			if t.name == "exploration_nodes" {
				payload := transferObject(r["payload"])
				// Keep the visible graph and requirements, not execution internals.
				for key := range payload {
					switch key {
					case "summary", "description", "evidence", "acceptance", "root_requirement", "delivery_sha256", "title", "goal", "text":
					default:
						delete(payload, key)
					}
				}
			}
			if binary {
				digest := dt.Text(r["digest"])
				name := dt.Text(r["name"])
				file := name
				if t.name == "domain_artifacts" {
					file = dt.Text(r["source_path"])
				}
				if sel.Forbidden[digest] || !dt.SafePath(file) || artifactgit.Exclusion(name, file, "", nil) != "" {
					m.Warn("protected")
					continue
				}
				actual, e := dt.Inspect(ctx, bytes.NewReader(data), int64(len(data)), redact)
				if errors.Is(e, dt.ErrSensitive) {
					sel.Forbidden[digest] = true
					m.Warn("protected")
					continue
				}
				if e != nil || actual != digest {
					rows.Close()
					return nil, dt.ErrInvalid
				}
				expanded += int64(len(data))
				if len(data) > dt.MaxSnapshot || expanded > dt.MaxBytes {
					rows.Close()
					return nil, dt.ErrLimit
				}
				if err = w.Add(digest, int64(len(data)), bytes.NewReader(data)); err != nil {
					rows.Close()
					return nil, err
				}
			}
			m.Rows[t.name] = append(m.Rows[t.name], r)
		}
		if err = rows.Err(); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	owners := m.Owners()
	m.Pins = slices.DeleteFunc(m.Pins, func(p dt.Pin) bool {
		if !owners[p.OwnerKey()] || !p.Valid() || redact(p.Path) != p.Path {
			m.Warn("missing_selection")
			return true
		}
		return false
	})
	for o := range owners {
		if busy != nil && busy(o) {
			return nil, dt.ErrBusy
		}
	}
	allowed := map[int64]bool{}
	for _, row := range m.Rows["domain_artifacts"] {
		allowed[dt.ID(row["id"])] = true
	}
	for _, r := range m.Rows["domain_references"] {
		if !allowed[dt.ID(r["artifact_id"])] {
			m.Warn("unavailable_reference")
		}
	}
	if err = selectTransferPaths(m, sel, allowed); err != nil {
		return nil, err
	}
	if err = sel.Pack(ctx, m, dir, sandbox, redact, w); err != nil {
		return nil, err
	}
	for _, f := range m.Files {
		expanded += f.Size
		if expanded > dt.MaxBytes {
			return nil, dt.ErrLimit
		}
	}
	for owner := range owners {
		if busy != nil && busy(owner) {
			return nil, dt.ErrBusy
		}
	}
	var stable bool
	err = s.pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM public.projects WHERE id=$1 AND transfer_pins=$2)
 AND NOT EXISTS(SELECT FROM public.explorations WHERE project_id=$1 AND status='open')`, project, pins).Scan(&stable)
	if err != nil {
		return nil, err
	}
	if !stable {
		return nil, dt.ErrChanged
	}
	return m, nil
}
