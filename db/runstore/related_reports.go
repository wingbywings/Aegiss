package runstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Only the immutable request can authorize a lookup, never model-created
// goals, hints, search queries or text inside a retrieved report.
var taskMention = regexp.MustCompile(`(?i)(?:(?:任务|\btask\b)\s*[#＃]|\bsource_task\b"?\s*[=:：])\s*([0-9]+)\b`)
var reportRequest = regexp.MustCompile(`(?i)报告|报表|对比|比较|清单|成果|交付|report|comparison|deliverable`)
var addedName = regexp.MustCompile(`(?i)(?:添加|新增|纳入|追加|增加|补充|\badd\b|\binclude\b)\s*(?:(?:a|an|the|new)\s+)*([a-z][a-z0-9_+-]*(?:\.[a-z0-9]+)*)`)
var itemLine = regexp.MustCompile(`(?m)^\s*[-*•]\s+([^\r\n]{1,80})$`)
var readmeReportPath = regexp.MustCompile(`(?i)(?:^|/)([0-9]+[-_])?readme\.`)

func RelatedTasks(request string) []int64 {
	var ids []int64
	for _, m := range taskMention.FindAllStringSubmatch(request, -1) {
		if id, err := strconv.ParseInt(m[1], 10, 64); err == nil && id > 0 && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

type reportDirectoryKey struct{}

// WithReportDirectory binds the trusted task parent for this runtime (local
// or sandbox). Never accept a directory or a source path from tool arguments.
func WithReportDirectory(ctx context.Context, parent string) context.Context {
	return context.WithValue(ctx, reportDirectoryKey{}, parent)
}

type TaskReport struct {
	modified        time.Time
	ResearchVersion int64    `json:"research_version_id,omitempty"`
	Revision        int64    `json:"revision,omitempty"`
	Version         int64    `json:"artifact_id,omitempty"`
	Task            int64    `json:"source_task"`
	Name            string   `json:"name"`
	Digest          string   `json:"sha256"`
	Items           []string `json:"items,omitempty"`
	Content         string   `json:"content,omitempty"`
}

var ErrReportUnauthorized = errors.New("prior task is not explicitly linked or eligible")
var errReport = errors.New("referenced report unavailable: require an explicitly referenced completed task in this domain with an intact text delivery")

const reportLimit = 64 << 10

func reportName(name string) bool {
	return name != "" && len(name) <= 255 && !strings.HasPrefix(name, ".") && !strings.ContainsAny(name, "/\\\r\n") &&
		slices.Contains([]string{".md", ".txt"}, strings.ToLower(filepath.Ext(name)))
}

func publishedReportPath(p string) bool {
	if p == "" || len(p) > 255 || strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") || strings.ContainsAny(p, "\\\r\n\x00") {
		return false
	}
	if strings.HasPrefix(strings.ToLower(p), "mcp/") || readmeReportPath.MatchString(p) {
		return false
	}
	segs := strings.Split(p, "/")
	for _, seg := range segs {
		if seg == "" || strings.HasPrefix(seg, ".") {
			return false
		}
	}
	return slices.Contains([]string{".md", ".txt"}, strings.ToLower(filepath.Ext(segs[len(segs)-1])))
}

type publishedReportCandidate struct {
	ID      int64
	Path    string
	Digest  string
	Content string
}

// selectPublishedReport expects candidates ordered by id DESC so the newest
// version of each source_path wins during deduplication.
func selectPublishedReport(candidates []publishedReportCandidate, summary string, requireSummary bool) (publishedReportCandidate, bool) {
	seen := map[string]bool{}
	var dedup []publishedReportCandidate
	for _, c := range candidates {
		if requireSummary {
			if !reportName(c.Path) {
				continue
			}
		} else if !publishedReportPath(c.Path) {
			continue
		}
		key := strings.ToLower(c.Path)
		if seen[key] {
			continue
		}
		seen[key] = true
		dedup = append(dedup, c)
	}
	if len(dedup) == 0 {
		return publishedReportCandidate{}, false
	}
	if requireSummary {
		for _, c := range dedup {
			if containsItem(summary, c.Path) {
				return c, true
			}
		}
		return publishedReportCandidate{}, false
	}
	if len(dedup) == 1 {
		return dedup[0], true
	}
	var matched []publishedReportCandidate
	for _, c := range dedup {
		base := filepath.Base(c.Path)
		if containsItem(summary, c.Path) || (base != c.Path && containsItem(summary, base)) {
			matched = append(matched, c)
		}
	}
	if len(matched) == 1 {
		return matched[0], true
	}
	return publishedReportCandidate{}, false
}

func extractReportItems(goal, content string, existing []string) []string {
	items := slices.Clone(existing)
	for _, m := range itemLine.FindAllStringSubmatch(goal, -1) {
		item := strings.TrimSpace(m[1])
		if item != "" && hasComparisonRow(content, item) && !slices.Contains(items, item) {
			items = append(items, item)
		}
	}
	return items
}

func loadReportIndex(ctx context.Context, tx *sql.Tx, source, sourceRevision int64) (TaskReport, bool, error) {
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT detail FROM public.task_activities WHERE exploration_id=$1 AND kind='report_index' AND worker='system' ORDER BY id DESC LIMIT 1`, source).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return TaskReport{}, false, nil
	}
	if err != nil {
		return TaskReport{}, false, err
	}
	var index TaskReport
	if json.Unmarshal(raw, &index) != nil || index.Task != source || max(index.Revision, 1) != sourceRevision {
		return TaskReport{}, true, errReport
	}
	return index, true, nil
}

func resolvePublishedTaskReport(ctx context.Context, tx *sql.Tx, project, source int64, summary string, hasIndex bool, index TaskReport, lock bool) (TaskReport, error) {
	var empty TaskReport
	if hasIndex && index.ResearchVersion != 0 {
		return empty, errReport
	}
	if hasIndex && index.Name == "" {
		var withdrawnOnly bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(
  SELECT 1 FROM public.research_periods p
  WHERE p.project_id=$1 AND p.exploration_id=$2
    AND EXISTS(SELECT 1 FROM public.research_versions v WHERE v.period_id=p.id AND v.withdrawn_at IS NOT NULL)
    AND NOT EXISTS(SELECT 1 FROM public.research_versions v WHERE v.period_id=p.id AND v.withdrawn_at IS NULL AND v.status IN ('validated','accepted','confirmed'))
)`, project, source).Scan(&withdrawnOnly)
		if err != nil {
			return empty, err
		}
		if withdrawnOnly {
			return empty, errReport
		}
	}
	suffix := ""
	if lock {
		suffix = " FOR SHARE"
	}
	if hasIndex && index.Name != "" {
		if index.Digest == "" {
			return empty, errReport
		}
		r := TaskReport{Task: source, Items: slices.Clone(index.Items)}
		err := tx.QueryRowContext(ctx, `SELECT id,source_path,digest,body FROM public.domain_artifacts
 WHERE project_id=$1 AND source_task=$2 AND withdrawn_at IS NULL AND NOT is_material AND kind='material'
 AND digest=$3 AND (lower(source_path)=lower($4) OR lower(regexp_replace(source_path,'^.*/',''))=lower($4))
 AND source_path !~* '^mcp/' AND octet_length(body) BETWEEN 1 AND $5 ORDER BY id DESC LIMIT 1`+suffix, project, source, index.Digest, index.Name, reportLimit).Scan(&r.Version, &r.Name, &r.Digest, &r.Content)
		if errors.Is(err, sql.ErrNoRows) {
			return empty, errReport
		}
		if err != nil {
			return empty, err
		}
		if !publishedReportPath(r.Name) && !reportName(r.Name) {
			return empty, errReport
		}
		return r, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,source_path,digest,body FROM public.domain_artifacts
 WHERE project_id=$1 AND source_task=$2 AND withdrawn_at IS NULL AND NOT is_material AND kind='material'
 AND source_path !~* '^mcp/' AND source_path ~* '[.](md|txt)$'
 AND octet_length(body) BETWEEN 1 AND $3 ORDER BY id DESC LIMIT 100`+suffix, project, source, reportLimit)
	if err != nil {
		return empty, err
	}
	defer rows.Close()
	var candidates []publishedReportCandidate
	for rows.Next() {
		var c publishedReportCandidate
		if err = rows.Scan(&c.ID, &c.Path, &c.Digest, &c.Content); err != nil {
			return empty, err
		}
		candidates = append(candidates, c)
	}
	if err = rows.Err(); err != nil {
		return empty, err
	}
	chosen, ok := selectPublishedReport(candidates, summary, !hasIndex)
	if !ok {
		return empty, errReport
	}
	return TaskReport{Version: chosen.ID, Task: source, Name: chosen.Path, Digest: chosen.Digest, Content: chosen.Content}, nil
}

func readReport(ctx context.Context, task int64, name string) (TaskReport, error) {
	var r TaskReport
	parent, _ := ctx.Value(reportDirectoryKey{}).(string)
	if parent == "" || task <= 0 || !reportName(name) {
		return r, errReport
	}
	base, err := os.OpenRoot(parent)
	if err != nil {
		return r, errReport
	}
	defer base.Close()
	id := strconv.FormatInt(task, 10)
	dir, err := base.Lstat(id)
	if err != nil || !dir.IsDir() {
		return r, errReport
	}
	root, err := base.OpenRoot(id)
	if err != nil {
		return r, errReport
	}
	defer root.Close()
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > reportLimit {
		return r, errReport
	}
	f, err := root.Open(name)
	if err != nil {
		return r, errReport
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(st, actual) {
		return r, errReport
	}
	data, err := io.ReadAll(io.LimitReader(f, reportLimit+1))
	if err != nil || int64(len(data)) != st.Size() || !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
		return r, errReport
	}
	return TaskReport{modified: st.ModTime(), Task: task, Name: name, Content: string(data), Digest: fmt.Sprintf("%x", sha256.Sum256(data))}, nil
}

// Index only a root-level text delivery named in the closing summary and
// backed by a successful Write. Historical tasks use the same rules lazily.
var writtenFile = regexp.MustCompile(`^(?:Created|Wrote|Updated|Overwrote) (.+) \([0-9]+ bytes\)$`)

func findDelivery(ctx context.Context, tx *sql.Tx, task int64, summary string) (TaskReport, error) {
	// Prefer execution receipts. A workspace path alone cannot establish that
	// the current revision produced the bytes now stored there.
	rows, err := tx.QueryContext(ctx, `SELECT r.target,r.digest FROM public.execution_receipts r
 JOIN public.explorations e ON e.id=r.exploration_id AND e.revision=r.revision
 JOIN public.exploration_attempts a ON a.id=r.attempt_id AND a.state='done'
 JOIN public.exploration_nodes n ON n.id=a.intent_id AND n.state='done' AND n.attempt_id=a.id
 WHERE e.id=$1 AND r.state='ok' AND r.tool IN ('Write','Edit','MultiEdit') ORDER BY r.id DESC LIMIT 100`, task)
	if err != nil {
		return TaskReport{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var name, digest string
		if err = rows.Scan(&name, &digest); err != nil {
			return TaskReport{}, err
		}
		if reportName(name) && containsItem(summary, name) {
			r, err := readReport(ctx, task, name)
			if err != nil || r.Digest != digest {
				return TaskReport{}, errReport
			}
			return r, nil
		}
	}
	if err = rows.Err(); err != nil {
		return TaskReport{}, err
	}
	// The textual fallback applies only to pre-migration activity.
	rows, err = tx.QueryContext(ctx, `SELECT a.summary FROM public.task_activities a JOIN public.explorations e ON e.id=a.exploration_id
 WHERE e.id=$1 AND e.revision=1 AND a.attempt_id=0 AND a.kind='tool_result' AND a.tool='Write' AND NOT a.is_error ORDER BY a.id DESC LIMIT 100`, task)
	if err != nil {
		return TaskReport{}, err
	}
	defer rows.Close()
	parent, _ := ctx.Value(reportDirectoryKey{}).(string)
	for rows.Next() {
		var receipt string
		if err := rows.Scan(&receipt); err != nil {
			return TaskReport{}, err
		}
		m := writtenFile.FindStringSubmatch(receipt)
		if m == nil {
			continue
		}
		name := filepath.Base(m[1])
		if !reportName(name) || !containsItem(summary, name) {
			continue
		}
		if m[1] != filepath.Join(parent, fmt.Sprint(task), name) && m[1] != "/workspace/"+name && m[1] != name {
			continue
		}
		return readReport(ctx, task, name)
	}
	if err := rows.Err(); err != nil {
		return TaskReport{}, err
	}
	return TaskReport{}, errReport
}

func logReport(ctx context.Context, tx *sql.Tx, task, intent int64, kind string, r TaskReport) error {
	r.Content = ""
	if kind == "report_index" {
		if err := tx.QueryRowContext(ctx, `SELECT revision FROM public.explorations WHERE id=$1`, task).Scan(&r.Revision); err != nil {
			return err
		}
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO public.task_activities(exploration_id,intent_id,worker,kind,summary,detail,attempt_id)
 VALUES($1,NULLIF($2::bigint,0),'system',$3,$4,$5,$6)`, task, intent, kind, fmt.Sprintf("Task #%d %s sha256=%s", r.Task, r.Name, r.Digest), string(raw), ExecutionAttempt(ctx))
	return err
}

func indexDelivery(ctx context.Context, tx *sql.Tx, id int64, summary string) error {
	if ctx.Value(reportDirectoryKey{}) == nil {
		return nil
	}
	r, err := findDelivery(ctx, tx, id, summary)
	if errors.Is(err, errReport) {
		return nil
	}
	if err != nil {
		return err
	}
	return logReport(ctx, tx, id, 0, "report_index", r)
}

func (s *AegissStore) RelatedReport(ctx context.Context, project, current, intent, source int64) (TaskReport, error) {
	var empty TaskReport
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback()
	var request, goal, summary string
	var completed time.Time
	var sourceRevision int64
	err = tx.QueryRowContext(ctx, `SELECT c.goal||E'\n'||c.description, p.goal,p.summary,p.updated_at,p.revision
 FROM public.explorations c JOIN public.explorations p ON p.project_id=c.project_id
 WHERE c.project_id=$1 AND c.id=$2 AND c.status='open' AND p.id=$3 AND p.id<c.id AND p.status='achieved'
 AND ($4::bigint=0 OR EXISTS (SELECT 1 FROM public.exploration_nodes WHERE exploration_id=c.id AND id=$4 AND revision=c.revision AND attempt_id=$5 AND kind='intent' AND state='running'))`, project, current, source, intent, ExecutionAttempt(ctx)).Scan(&request, &goal, &summary, &completed, &sourceRevision)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return empty, err
	}
	if err != nil {
		return empty, ErrReportUnauthorized
	}
	if !slices.Contains(RelatedTasks(request), source) {
		var linked bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM public.research_periods cur
 WHERE cur.project_id=$1 AND cur.exploration_id=$2
 AND (
   cur.source_exploration_id=$3
   OR EXISTS (
     SELECT 1 FROM public.research_periods prev
     WHERE prev.project_id=cur.project_id
       AND prev.series_id=cur.series_id
       AND prev.exploration_id=$3
       AND prev.period_no < cur.period_no
   )
 )
)`, project, current, source).Scan(&linked)
		if err != nil {
			return empty, err
		}
		if !linked {
			return empty, ErrReportUnauthorized
		}
	}
	var r TaskReport
	index, hasIndex, err := loadReportIndex(ctx, tx, source, sourceRevision)
	if err != nil {
		return empty, err
	}
	switch {
	case !hasIndex:
		r, err = findDelivery(ctx, tx, source, summary)
		// Legacy reports have no completion digest. Reject a workspace file
		// edited after settlement instead of treating it as the historical output.
		if err == nil && r.modified.After(completed) {
			err = errReport
		}
		if errors.Is(err, errReport) {
			r, err = resolvePublishedTaskReport(ctx, tx, project, source, summary, false, TaskReport{}, true)
		}
	case index.ResearchVersion != 0:
		err = tx.QueryRowContext(ctx, `SELECT report FROM public.research_versions WHERE project_id=$1 AND exploration_id=$2 AND revision=$3 AND id=$4 AND withdrawn_at IS NULL AND status IN ('validated','accepted','confirmed') AND octet_length(report) BETWEEN 1 AND $5`, project, source, sourceRevision, index.ResearchVersion, reportLimit).Scan(&index.Content)
		if errors.Is(err, sql.ErrNoRows) {
			return empty, errReport
		}
		if err != nil {
			return empty, err
		}
		if fmt.Sprintf("%x", sha256.Sum256([]byte(index.Content))) != index.Digest {
			return empty, errReport
		}
		r = index
	case index.Name == "":
		r, err = resolvePublishedTaskReport(ctx, tx, project, source, summary, true, index, true)
	default:
		r, err = readReport(ctx, source, index.Name)
		if err == nil && r.Digest == index.Digest {
			r.Items = index.Items
		} else if err == nil || errors.Is(err, errReport) {
			r, err = resolvePublishedTaskReport(ctx, tx, project, source, summary, true, index, true)
		}
	}
	if err != nil {
		return empty, err
	}
	if r.Version != 0 {
		if _, err = tx.ExecContext(ctx, `INSERT INTO public.domain_references(project_id,exploration_id,artifact_id) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, project, current, r.Version); err != nil {
			return empty, err
		}
	}
	var withheld bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.domain_artifacts WHERE project_id=$1 AND source_task=$2 AND source_path=$3 AND withdrawn_at IS NOT NULL AND digest=$4)`, project, source, r.Name, r.Digest).Scan(&withheld)
	if err != nil || (r.Version == 0 && withheld) {
		return empty, errReport
	}
	r.Items = extractReportItems(goal, r.Content, r.Items)
	r.Revision = sourceRevision
	if err := logReport(ctx, tx, current, intent, "report_read", r); err != nil {
		return empty, err
	}
	return r, tx.Commit()
}

func containsItem(text, item string) bool {
	return regexp.MustCompile(`(?i)(?:^|[^a-z0-9_])` + regexp.QuoteMeta(item) + `(?:$|[^a-z0-9_])`).MatchString(text)
}
