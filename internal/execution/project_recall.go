package execution

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/credential"
	"github.com/wingbywings/Aegiss/internal/memory"
	"github.com/wingbywings/Aegiss/internal/report"
	"github.com/wingbywings/Aegiss/internal/resource"
	"github.com/wingbywings/Aegiss/internal/taskplan"
)

type priorDelivery struct {
	Task      int64  `json:"task_id,string"`
	Run       int64  `json:"run_id,string"`
	Name      string `json:"name"`
	SHA       string `json:"sha256"`
	Confirmed bool   `json:"completed"`
	Text      string `json:"text,omitempty"`
}

type researchContext struct {
	HistoryStatus string          `json:"history_status,omitempty"`
	History       []priorDelivery `json:"project_results,omitempty"`
	Pages         []report.Page   `json:"public_pages,omitempty"`
	Unavailable   []string        `json:"unavailable,omitempty"`
	Searched      bool            `json:"searched,omitempty"`
}

func refersToHistory(query string) bool {
	return strings.Contains(query, "原") && includesAny(query, "列表", "清单", "名单", "对比") ||
		includesAny(query, "领域中", "领域里", "领域内", "同领域", "本领域", "项目中", "项目里", "项目内", "同项目", "本项目", "已分析", "分析过", "已有成果", "已有报告",
			"上次", "之前", "上个", "上轮", "历史", "此前", "原有", "原来", "原列表", "纳入", "原清单", "原报告", "原名单", "原方案", "原数据", "原文", "原先", "继续对比", "前一个",
			"previous", "prior ", "last task", "earlier", "baseline", "already analyzed", "in this project", "in this domain")
}

var taskMention = regexp.MustCompile(`(?i)(?:任务\s*[#＃]?|task\s*#?|[#＃])\s*([1-9][0-9]*)`)
var keywords = regexp.MustCompile(`[a-z0-9]{3,}`)

func selectedTasks(def taskplan.Definition, query string) []int64 {
	var ids []int64
	add := func(value string) {
		id, err := strconv.ParseInt(value, 10, 64)
		if err == nil && id > 0 && !slices.Contains(ids, id) && len(ids) < 10 {
			ids = append(ids, id)
		}
	}
	if def.Options != nil {
		for _, id := range def.Options.Related {
			add(id)
		}
	}
	for _, match := range taskMention.FindAllStringSubmatch(query, 10) {
		add(match[1])
	}
	return ids
}

func includesAny(text string, words ...string) bool {
	for _, w := range words {
		if strings.Contains(text, w) {
			return true
		}
	}
	return false
}

func historyScorer(query string) func(db.ProjectDelivery) int {
	var terms, words []string
	for _, t := range memory.HanTermsLimit(query, 64) {
		if includesAny(t, "任务", "之前", "上次", "对比", "列表", "分析", "报告", "请把", "提供", "一个", "内容", "结果", "项目", "领域", "域中", "目中", "已经", "析过", "过的", "给出") {
			continue
		}
		terms = append(terms, t)
	}
	for _, t := range keywords.FindAllString(query, 24) {
		if !strings.Contains(" previous compare with task report list the and results ", " "+t+" ") {
			words = append(words, t)
		}
	}
	return func(d db.ProjectDelivery) int {
		text := strings.ToLower(d.Goal + " " + d.Description + " " + d.File.Name)
		score := 0
		for _, t := range terms {
			if strings.Contains(text, t) {
				score++
			}
		}
		for _, t := range words {
			if strings.Contains(text, t) {
				score += 2
			}
		}
		return score
	}
}

// Topic matching only resolves exact project catalog entries. Never send search
// terms, task data, file contents or model-generated URLs to the network.
func matchPublic(query string, s report.Source) bool {
	if strings.Contains(query, strings.ToLower(s.Label)) {
		return true
	}
	u, err := url.Parse(s.URL)
	if err != nil {
		return false
	}
	terms := keywords.FindAllString(strings.ToLower(u.Hostname()), -1)
	for _, token := range terms {
		if len(token) >= 5 && !slices.Contains([]string{"support", "about", "learn", "developer", "developers", "pages", "github", "google", "example"}, token) && strings.Contains(query, token) {
			return true
		}
	}
	return false
}

func (p layerPlanner) readPublic(ctx context.Context, session db.AgentSession, query string, rc *researchContext, linked []report.Source) error {
	run := p.claim.Run
	catalog, err := report.Catalog(p.engine.DataDir, run.ProjectID)
	if err != nil {
		return stalled("report_sources_revoked")
	}
	var sources []report.Source
	for _, s := range slices.Concat(linked, catalog) {
		if len(sources)+len(rc.Pages)+len(rc.Unavailable) >= 6 {
			break
		}
		if (!slices.Contains(linked, s) && !matchPublic(query, s)) || slices.ContainsFunc(sources, func(other report.Source) bool { return other.URL == s.URL }) || slices.Contains(rc.Unavailable, s.Label) || slices.ContainsFunc(rc.Pages, func(v report.Page) bool { return v.URL == s.URL }) {
			continue
		}
		sources = append(sources, s)
	}
	if len(sources) == 0 {
		return nil
	}
	worker, err := p.deliveryWorker(ctx, session, fmt.Sprintf("@sources-%t", rc.Searched), taskplan.Definition{Goal: query})
	if err != nil {
		return err
	}
	if worker.Role.Allows("read_public") {
		_, err = BoundTool(ctx, worker.Role, "read_public", func() (struct{}, error) { return struct{}{}, p.fetchSources(ctx, worker, rc, sources, linked) })
		if err != nil {
			return err
		}
	}
	return p.engine.Store.FinishSourceCollection(ctx, *p.claim, worker)
}

func (p layerPlanner) fetchSources(ctx context.Context, session db.AgentSession, rc *researchContext, sources, linked []report.Source) error {
	run := p.claim.Run
	work, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	found := make([]report.Page, len(sources))
	var group sync.WaitGroup
	for i, s := range sources {
		if err := p.engine.Store.RecordReportProgress(ctx, *p.claim, session, "source.reading", s.Label+" · "+s.URL); err != nil {
			group.Wait()
			return err
		}
		group.Go(func() {
			var source *resource.HTTPSource
			var err error
			extract := report.ResearchPage
			if slices.Contains(linked, s) {
				source, err = resource.OpenPublicPage(run.ProjectID, s.URL)
				extract = report.LinkedPage
			} else {
				source, err = resource.OpenHTTPSource(run.ProjectID, s.URL)
			}
			if err != nil {
				return
			}
			defer source.Close()
			raw, err := source.Read(work, 3<<20)
			if err == nil {
				found[i], _ = extract(s, raw)
			}
		})
	}
	group.Wait()
	for i, s := range sources {
		kind := "source.extracted"
		if found[i].SHA == "" {
			kind = "source.unavailable"
			rc.Unavailable = append(rc.Unavailable, s.Label)
		} else {
			rc.Pages = append(rc.Pages, found[i])
		}
		if err := p.engine.Store.RecordReportProgress(ctx, *p.claim, session, kind, s.Label+" · "+s.URL); err != nil {
			return err
		}
	}
	return nil
}

func (p layerPlanner) research(ctx context.Context, session db.AgentSession, scope *plannerScope, search string) error {
	def, run := p.claim.Definition, p.claim.Run
	query := strings.ToLower(def.Goal + " " + def.Description + " " + strings.Join(scope.Hints, " "))
	manual := search != ""
	var linked []report.Source
	if !manual && !session.Role.Settings["read_public"].Disabled {
		var err error
		linked, err = p.engine.linkedSources(ctx, run, def)
		if err != nil {
			return err
		}
	}
	ids := selectedTasks(def, query)
	if manual {
		query = strings.ToLower(search)
		if len(ids) == 0 {
			ids = selectedTasks(def, query)
		}
	}
	// Workers keep their original snapshot while the planner looks up more
	// evidence. Only subsequent assignments should see the new results.
	rc := &researchContext{}
	if prev := scope.Research; prev != nil {
		rc.History = slices.Clone(prev.History)
		rc.Pages = slices.Clone(prev.Pages)
		rc.Unavailable = slices.Clone(prev.Unavailable)
	}
	rc.Searched = manual
	prior := refersToHistory(query)
	wantWeb := len(linked) > 0 || includesAny(query, "查询", "查找", "调研", "官网", "联网", "搜索", "比较", "对比", "价格", "最新", "research", "look up", "search", "compare", "pricing")
	if !manual && len(ids) == 0 && !prior && !wantWeb {
		return nil
	}
	if len(ids) > 0 || prior || manual {
		candidates, err := p.engine.Store.ProjectDeliveries(ctx, run, ids)
		if err != nil {
			return err
		}
		if len(candidates) == 0 && len(ids) == 0 {
			rc.HistoryStatus = "no_eligible_project_results"
		} else {
			rc.HistoryStatus = "no_matching_results"
		}
		score := historyScorer(query)
		slices.SortStableFunc(candidates, func(a, b db.ProjectDelivery) int { return score(b) - score(a) })
		seen := map[int64]bool{}
		remaining := 16 << 10
		for _, h := range rc.History {
			seen[h.Task] = true
			remaining -= len(h.Text)
		}
		for _, d := range candidates {
			if len(rc.History) >= 3 || remaining < 256 {
				break
			}
			if seen[d.Task] || len(ids) == 0 && score(d) == 0 && (!prior || len(rc.History) > 0) {
				continue
			}
			raw, err := ReadArtifact(p.engine.DataDir, run.ProjectID, d.Run, d.File)
			if err != nil || !utf8.Valid(raw) || strings.ContainsRune(string(raw), 0) {
				continue
			}
			body := strings.ToValidUTF8(string(raw[:min(remaining, len(raw), 8192)]), "")
			rc.History = append(rc.History, priorDelivery{d.Task, d.Run, d.File.Name, d.File.SHA256, d.Confirmed, body})
			remaining -= len(body)
			seen[d.Task] = true
			kind := "project.recalled"
			if !d.Confirmed {
				kind = "project.provisional"
			}
			ref := fmt.Sprintf("#%d · Run #%d · %s · %s", d.Task, d.Run, d.File.Name, d.File.SHA256[:12])
			if err := p.engine.Store.RecordReportProgress(ctx, *p.claim, session, kind, ref); err != nil {
				return err
			}
		}
		if len(rc.History) > 0 {
			rc.HistoryStatus = "available"
		}
	}
	if (wantWeb || manual) && !session.Role.Settings["read_public"].Disabled {
		if err := p.readPublic(ctx, session, query, rc, linked); err != nil {
			return err
		}
	}
	scope.Research = rc
	return nil
}

func (p layerPlanner) pinResearch(ctx context.Context, scope plannerScope) error {
	if scope.Research == nil {
		return nil
	}
	refs := *scope.Research
	refs.History = slices.Clone(refs.History)
	for i := range refs.History {
		refs.History[i].Text = ""
	}
	raw, err := json.Marshal(refs)
	if err != nil {
		return err
	}
	if p.engine.ProjectRedactor != nil {
		redact, err := p.engine.ProjectRedactor(ctx, p.claim.Run.ProjectID)
		if err != nil {
			return err
		}
		raw, err = credential.RedactJSONStrings(raw, redact)
		if err != nil {
			return err
		}
	}
	return p.engine.Store.PinResearch(ctx, *p.claim, raw)
}

func (e Engine) restoreResearch(ctx context.Context, run db.ProjectRun) (*researchContext, error) {
	raw, err := e.Store.PinnedResearch(ctx, run)
	if err != nil || len(raw) == 0 {
		return nil, err
	}
	var rc researchContext
	if err = json.Unmarshal(raw, &rc); err != nil {
		return nil, err
	}
	if len(rc.Pages) > 0 {
		available, err := report.Catalog(e.DataDir, run.ProjectID)
		if err != nil {
			return nil, err
		}
		def, err := e.Store.RunDefinition(ctx, run)
		if err != nil {
			return nil, err
		}
		linked, err := e.linkedSources(ctx, run, def)
		if err != nil {
			return nil, err
		}
		available = append(available, linked...)
		for _, page := range rc.Pages {
			if !slices.Contains(available, page.Source) {
				return nil, report.ErrSource
			}
		}
	}
	for i, h := range rc.History {
		items, err := e.Store.ProjectDeliveries(ctx, run, []int64{h.Task})
		if err != nil {
			return nil, err
		}
		for _, d := range items {
			if d.Run != h.Run || d.File.SHA256 != h.SHA || d.File.Name != h.Name {
				continue
			}
			body, err := ReadArtifact(e.DataDir, run.ProjectID, d.Run, d.File)
			if err != nil {
				return nil, err
			}
			rc.History[i].Text = strings.ToValidUTF8(string(body[:min(len(body), 8192)]), "")
			break
		}
		if rc.History[i].Text == "" {
			return nil, report.ErrSource
		}
	}
	return &rc, nil
}

var lookupTool = llm.ToolSchema{Name: "search_project", Description: "补查同项目已核验的历史交付、按主题检索本项目许可的公开资料。只允许一次，不接受地址、路径或项目编号。", InputSchema: map[string]any{
	"type": "object", "additionalProperties": false, "required": []string{"search"}, "properties": map[string]any{"search": map[string]any{"type": "string", "maxLength": 180}},
}}

// A delivery already present in the worker's context needs no attachment.
// Remove only redundant references. Never map them to a real upload or
// discard unknown inputs: ValidateDelegation must still reject those.
func dropContextInputs(uploads []string, workers []taskplan.Subgoal, rc *researchContext) {
	if rc == nil || len(rc.History)+len(rc.Pages) == 0 {
		return
	}
	known := map[string]bool{}
	for _, h := range rc.History {
		if h.Text == "" {
			continue
		}
		known[h.Name] = true
		known[strconv.FormatInt(h.Task, 10)] = true
		known[strconv.FormatInt(h.Run, 10)] = true
	}
	for _, p := range rc.Pages {
		if len(p.Passages) > 0 {
			known[p.URL] = true
		}
	}
	for i := range workers {
		workers[i].Inputs = slices.DeleteFunc(workers[i].Inputs, func(ref string) bool {
			return known[ref] && !slices.Contains(uploads, ref)
		})
	}
}
