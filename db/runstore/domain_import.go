package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	dt "github.com/wingbywings/Aegiss/internal/domaintransfer"
)

type transferIDs map[string]map[int64]int64

// Reserve fresh destination IDs before rewriting forward references. Sequence
// values are never taken from the source or reset in the destination.
func reserveTransferIDs(ctx context.Context, tx *sql.Tx, m *dt.Manifest) (transferIDs, error) {
	ids := transferIDs{}
	for _, t := range transferTables {
		if !strings.HasPrefix(t.fields, "id,") {
			continue
		}
		rows := m.Rows[t.name]
		ids[t.name] = map[int64]int64{}
		if len(rows) == 0 {
			continue
		}
		seq, err := tx.QueryContext(ctx, `SELECT nextval(pg_get_serial_sequence($1,'id')) FROM generate_series(1,$2::int)`, "public."+t.name, len(rows))
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			old := dt.ID(r["id"])
			if old <= 0 || ids[t.name][old] != 0 || !seq.Next() {
				seq.Close()
				return nil, dt.ErrInvalid
			}
			var id int64
			if err = seq.Scan(&id); err != nil {
				seq.Close()
				return nil, err
			}
			ids[t.name][old] = id
		}
		if err = seq.Close(); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

var transferArtifactMention = regexp.MustCompile(`(?i)\bartifact_id\b"?\s*[=:：]\s*([0-9]+)\b`)

func (ids transferIDs) request(text string) string {
	for _, entry := range []struct {
		rx    *regexp.Regexp
		table string
	}{{taskMention, "explorations"}, {transferArtifactMention, "domain_artifacts"}} {
		text = entry.rx.ReplaceAllStringFunc(text, func(match string) string {
			digits := entry.rx.FindStringSubmatch(match)[1]
			n, _ := strconv.ParseInt(digits, 10, 64)
			return strings.TrimSuffix(match, digits) + strconv.FormatInt(ids[entry.table][n], 10)
		})
	}
	return text
}

func (ids transferIDs) inputs(r dt.Row) {
	if r == nil {
		return
	}
	var deps = []any{}
	for _, v := range transferArray(r["dependencies"]) {
		dep := transferObject(v)
		id := ids["domain_artifacts"][dt.ID(dep["artifact_id"])]
		if id == 0 {
			continue
		}
		dep["artifact_id"] = id
		if dep["source_task"] != nil {
			dep["source_task"] = ids["explorations"][dt.ID(dep["source_task"])]
		}
		if p := dt.Text(dep["workspace_path"]); p != "" && !dt.SafePath(p) {
			continue
		}
		deps = append(deps, dep)
	}
	r["dependencies"] = deps
	paths := dt.Row{}
	for key, v := range transferObject(r["artifact_imports"]) {
		old, _ := strconv.ParseInt(key, 10, 64)
		if id := ids["domain_artifacts"][old]; id > 0 && dt.SafePath(dt.Text(v)) {
			paths[strconv.FormatInt(id, 10)] = v
		}
	}
	r["artifact_imports"] = paths
	for k, table := range map[string]string{"artifacts": "domain_artifacts", "uploads": "task_activities"} {
		if r[k] == nil {
			continue
		}
		out := []int64{}
		for _, v := range transferArray(r[k]) {
			if id := ids[table][dt.ID(v)]; id > 0 {
				out = append(out, id)
			}
		}
		r[k] = out
	}
}
func (ids transferIDs) acceptance(o dt.Row) {
	a := transferObject(o["acceptance"])
	if a == nil {
		return
	}
	if a["artifact_id"] != nil {
		a["artifact_id"] = ids["domain_artifacts"][dt.ID(a["artifact_id"])]
	}
	// Never run an imported verification command.
	delete(a, "command")
	delete(a, "url")
	if p := dt.Text(a["file"]); p != "" && !dt.SafePath(p) {
		delete(a, "file")
	}
}

var transferForeign = map[string]string{
	"exploration_id": "explorations", "source_task": "explorations", "root_id": "explorations", "source_execution_id": "explorations",
	"conversation_id": "conversations", "src_id": "exploration_nodes", "dst_id": "exploration_nodes", "fact_id": "exploration_nodes", "goal_id": "exploration_nodes", "source_node": "exploration_nodes",
	"subject_id": "knowledge_entities", "object_id": "knowledge_entities", "prior": "knowledge_versions",
	"artifact_id": "domain_artifacts", "trigger_id": "workbench_triggers", "run_fire_id": "research_fires",
}

func (ids transferIDs) rewrite(table string, r dt.Row) (bool, error) {
	for field, target := range transferForeign {
		if r[field] == nil {
			continue
		}
		id := ids[target][dt.ID(r[field])]
		if id == 0 {
			switch field {
			case "artifact_id":
				if table == "domain_references" {
					return false, nil
				}
				r["state"] = "withdrawn"
			case "run_fire_id", "source_execution_id":
			default:
				return false, dt.ErrInvalid
			}
			r[field] = nil
		} else {
			r[field] = id
		}
	}
	switch table {
	case "chat_agents":
		if !validCustomKey(dt.Text(r["agent_key"])) {
			return false, dt.ErrInvalid
		}
	case "explorations":
		if r["status"] == "open" || r["status"] == "paused" {
			r["status"] = "cancelled"
		}
		r["restricted_writes"] = true
		ids.inputs(r)
		for _, k := range []string{"goal", "description"} {
			r[k] = ids.request(dt.Text(r[k]))
		}
	case "exploration_revisions":
		ids.inputs(transferObject(r["inputs"]))
	case "exploration_nodes":
		p := transferObject(r["payload"])
		ids.acceptance(p)
		if r["kind"] == "goal" && p != nil {
			p["summary"] = ids.request(dt.Text(p["summary"]))
		}
		if r["kind"] == "intent" && (r["state"] == "open" || r["state"] == "running" || r["state"] == "paused") {
			r["state"] = "stopped"
		}
	case "workbench_triggers", "research_fires":
		config := transferObject(r["config"])
		delete(config, "extension_id")
		delete(config, "turbo_mode")
		ids.acceptance(config)
		if table == "research_fires" && r["state"] == "waiting" {
			return false, dt.ErrInvalid
		}
	case "domain_artifacts":
		if (r["kind"] != "material" && r["kind"] != "file") || !dt.SafePath(dt.Text(r["source_path"])) {
			return false, dt.ErrInvalid
		}
	case "exploration_deliveries":
		if !dt.SafePath(dt.Text(r["name"])) {
			return false, dt.ErrInvalid
		}
	case "knowledge_versions":
		for _, x := range transferArray(r["extraction_sources"]) {
			src := transferObject(x)
			if src == nil {
				return false, dt.ErrInvalid
			}
			id := ids["exploration_nodes"][dt.ID(src["id"])]
			if id == 0 || src["kind"] == "research" {
				r["state"] = "withdrawn"
			}
			src["id"] = id
		}
	case "task_activities", "conversation_activities":
		switch r["kind"] {
		case "user", "text", "assistant":
		case "attachments":
			if table != "task_activities" {
				return false, dt.ErrInvalid
			}
			var files []TaskFile
			if json.Unmarshal([]byte(dt.Text(r["detail"])), &files) != nil {
				return false, dt.ErrInvalid
			}
			for i, f := range files {
				files[i].ArtifactID = ids["domain_artifacts"][f.ArtifactID]
			}
			r["detail"] = transferJSON(files)
		case "report_index":
			if table != "task_activities" {
				return false, dt.ErrInvalid
			}
			var tr TaskReport
			if json.Unmarshal([]byte(dt.Text(r["detail"])), &tr) != nil {
				return false, dt.ErrInvalid
			}
			tr.Task = dt.ID(r["exploration_id"])
			tr.Version = ids["domain_artifacts"][tr.Version]
			tr.Content = ""
			tr.ResearchVersion = 0
			r["detail"] = transferJSON(tr)
		default:
			return false, dt.ErrInvalid
		}
	}
	return true, nil
}

// All insertion SQL is composed from the same closed projection used for export.
// jsonb_populate_record converts dates, arrays and JSON in PostgreSQL itself.
func installTable(ctx context.Context, tx *sql.Tx, t transferTable, rows []dt.Row, ids transferIDs, project int64, dir string) error {
	if len(rows) == 0 {
		return nil
	}
	fields := t.fields
	hasProject := strings.HasPrefix(t.filter, projectFilter)
	if hasProject {
		fields += ",project_id"
	}
	if t.name == "explorations" {
		fields += ",restricted_writes"
	}
	content := t.name == "domain_artifacts" || t.name == "exploration_deliveries"
	cols, selects := fields, fields
	if content {
		cols += ",content"
		selects += ",$2::bytea"
	}
	sqlText := "INSERT INTO public." + t.name + " (" + cols + ") OVERRIDING SYSTEM VALUE SELECT " + selects + " FROM jsonb_populate_record(NULL::public." + t.name + ",$1::jsonb)"
	stmt, err := tx.PrepareContext(ctx, sqlText)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, original := range rows {
		// Copy only the declared fields. Ignore neither extra IDs nor extra configuration.
		var r dt.Row
		if decodeTransfer([]byte(transferJSON(original)), &r) != nil || r == nil {
			return dt.ErrInvalid
		}
		for k := range r {
			if !strings.Contains(","+t.fields+",", ","+k+",") || strings.Contains(k, ",") {
				return dt.ErrInvalid
			}
		}
		if hasProject {
			r["project_id"] = project
		}
		if strings.HasPrefix(fields, "id,") {
			r["id"] = ids[t.name][dt.ID(r["id"])]
		}
		ok, err := ids.rewrite(t.name, r)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		args := []any{transferJSON(r)}
		if content {
			b, err := dt.Blob(dir, dt.Text(r["digest"]))
			if err != nil {
				return err
			}
			args = append(args, b)
		}
		if _, err = stmt.ExecContext(ctx, args...); err != nil {
			return err
		}
	}
	return nil
}

func (s *AegissStore) ImportDomain(ctx context.Context, m *dt.Manifest, name, dir, data string, sandbox bool) (int64, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 120 || m.Format != dt.Format {
		return 0, dt.ErrInvalid
	}
	for k := range m.Rows {
		if !slices.ContainsFunc(transferTables, func(t transferTable) bool { return t.name == k }) {
			return 0, dt.ErrInvalid
		}
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var project int64
	if err = tx.QueryRowContext(ctx, `INSERT INTO public.projects(name,mcp_visible,skill_allowlist) VALUES($1,false,'{}') RETURNING id`, name).Scan(&project); err != nil {
		return 0, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO public.knowledge_settings(project_id,recall,extract) VALUES($1,false,false)`, project); err != nil {
		return 0, err
	}
	ids, err := reserveTransferIDs(ctx, tx, m)
	if err != nil {
		return 0, err
	}
	for _, t := range transferTables {
		if err = installTable(ctx, tx, t, m.Rows[t.name], ids, project, dir); err != nil {
			return 0, err
		}
	}
	if err = backfillArtifactHistory(ctx, tx, project); err != nil {
		return 0, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE public.conversations c SET agent_instance_id=a.instance_id FROM public.chat_agents a WHERE c.project_id=$1 AND a.project_id=c.project_id AND c.agent_kind='custom' AND c.agent_key=a.agent_key`, project); err != nil {
		return 0, err
	}
	owners := map[dt.Owner]int64{{Scope: "project", ID: m.Project}: project}
	for scope, table := range map[string]string{"exploration": "explorations", "conversation": "conversations"} {
		for old, id := range ids[table] {
			owners[dt.Owner{Scope: scope, ID: old}] = id
		}
	}
	pins := []dt.Pin{}
	for _, pin := range m.Pins {
		pin.Owner = owners[pin.OwnerKey()]
		if !pin.Valid() {
			return 0, dt.ErrInvalid
		}
		pins = append(pins, pin)
	}
	if _, err = tx.ExecContext(ctx, "UPDATE public.projects SET transfer_pins=$2 WHERE id=$1", project, transferJSON(pins)); err != nil {
		return 0, err
	}
	undo, err := m.Publish(data, dir, sandbox, owners)
	if err != nil {
		undo()
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		// A broken connection can lose the commit acknowledgement. Never remove
		// files from a domain that actually committed.
		var found bool
		if e := s.pool.QueryRowContext(context.Background(), "SELECT EXISTS(SELECT FROM public.projects WHERE id=$1)", project).Scan(&found); e == nil {
			if found {
				return project, nil
			}
			undo()
		}
		return 0, errors.Join(dt.ErrInvalid, err)
	}
	return project, nil
}
