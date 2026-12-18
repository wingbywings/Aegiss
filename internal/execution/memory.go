package execution

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/memory"
	"github.com/wingbywings/Aegiss/internal/resource"
)

type MemoryService struct {
	Store           *db.AegissStore
	DataDir         string
	Redactor        func(context.Context, int64) (func(string) string, error)
	Profiles        []*resource.EmbeddingSource
	VectorReady     bool
	KnowledgeSource *resource.EmbeddingSource
	indexes         sync.Map // domain ID -> *db.KnowledgeIndex, scoped to this configuration generation
}

// Bind the redactor and retry state to the persisted owner, even when
// several domains use the same instance endpoint and model.
func (e Engine) KnowledgeIndex(project int64) *db.KnowledgeIndex {
	m := e.Memory
	if m == nil || !m.KnowledgeSource.Serves(project) {
		return nil
	}
	if idx, ok := m.indexes.Load(project); ok {
		return idx.(*db.KnowledgeIndex)
	}
	source := m.KnowledgeSource
	idx, _ := m.indexes.LoadOrStore(project, &db.KnowledgeIndex{
		ProjectID: project, Binding: source.Binding, Model: source.Model, Dimensions: source.Dimensions,
		Embed: func(ctx context.Context, input string) ([]float32, error) {
			clean, err := m.ProjectRedactor(ctx, project)
			if err != nil {
				return nil, err
			}
			return source.Embed(ctx, clean(input))
		},
	})
	return idx.(*db.KnowledgeIndex)
}

type MemorySearch struct {
	Items  []db.MemoryHit       `json:"items"`
	Mode   string               `json:"mode"`
	Reason string               `json:"reason,omitempty"`
	Index  db.MemoryIndexConfig `json:"index"`
}

func (m *MemoryService) ProjectRedactor(ctx context.Context, project int64) (func(string) string, error) {
	if m.Redactor == nil {
		return func(s string) string { return s }, nil
	}
	return m.Redactor(ctx, project)
}

func (m *MemoryService) Search(ctx context.Context, project int64, q db.MemoryQuery) (MemorySearch, error) {
	result := MemorySearch{Mode: "lexical"}
	q.Text = strings.TrimSpace(q.Text)
	if (q.Text == "" && q.Entity <= 0) || (q.Text != "" && !memory.BoundedText(q.Text, 512)) || q.Entity < 0 {
		return result, memory.ErrInvalid
	}
	redact, err := m.ProjectRedactor(ctx, project)
	if err != nil {
		return result, err
	}
	q.Text = redact(q.Text)
	result.Items, err = m.Store.LexicalMemory(ctx, project, q)
	if err != nil {
		return result, err
	}
	defer func() {
		for i := range result.Items {
			redactMemoryContent(&result.Items[i].Content, redact)
		}
	}()
	if q.Text == "" {
		return result, nil
	}
	settings, err := m.Store.MemorySettings(ctx, project)
	if err != nil {
		return result, err
	}
	result.Index = settings.Active
	if !m.VectorReady || settings.Active.Binding == "" {
		result.Reason = "semantic_index_not_ready"
		return result, nil
	}
	profile := m.profile(project, settings.Active.Binding)
	if profile == nil || profile.Dimensions != settings.Active.Dimensions {
		result.Reason = "embedding_model_unavailable"
		return result, nil
	}
	semantic, err := m.semantic(ctx, project, q.Text, profile)
	if err != nil {
		result.Reason = "semantic_query_unavailable"
		return result, nil
	}
	result.Mode = "hybrid"
	result.Items = fuseMemory(result.Items, semantic)
	if pending, err := m.Store.PendingMemoryEmbeddings(ctx, project, settings.Active, 1); err == nil && len(pending) > 0 {
		result.Reason = "semantic_index_catching_up"
	}
	return result, nil
}

func (m *MemoryService) profile(project int64, binding string) *resource.EmbeddingSource {
	for _, source := range m.Profiles {
		if source.Serves(project) && source.Binding == binding {
			return source
		}
	}
	return nil
}

func memoryIndexConfig(profile *resource.EmbeddingSource) db.MemoryIndexConfig {
	return db.MemoryIndexConfig{Binding: profile.Binding, Dimensions: profile.Dimensions}
}

func (m *MemoryService) semantic(ctx context.Context, project int64, query string, source *resource.EmbeddingSource) ([]db.MemoryHit, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	vector, err := source.Embed(ctx, query)
	if err != nil {
		return nil, err
	}
	return m.Store.SemanticMemory(ctx, project, memoryIndexConfig(source), vector)
}

func fuseMemory(lexical, semantic []db.MemoryHit) []db.MemoryHit {
	type ranked struct {
		hit   db.MemoryHit
		score float64
	}
	all := map[int64]*ranked{}
	for _, list := range [][]db.MemoryHit{lexical, semantic} {
		for rank, hit := range list {
			row := all[hit.ID]
			if row == nil {
				row = &ranked{hit: hit}
				all[hit.ID] = row
			}
			row.hit.Semantic = row.hit.Semantic || hit.Semantic
			row.score += 1 / float64(30+rank)
		}
	}
	rows := make([]*ranked, 0, len(all))
	for _, row := range all {
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.hit.Exact != b.hit.Exact {
			return a.hit.Exact
		}
		if a.hit.Graph != b.hit.Graph {
			return a.hit.Graph
		}
		if a.score != b.score {
			return a.score > b.score
		}
		return a.hit.ID < b.hit.ID
	})
	items := []db.MemoryHit{}
	for _, row := range rows[:min(len(rows), 30)] {
		items = append(items, row.hit)
	}
	return items
}

func redactMemoryContent(item *memory.Content, redact func(string) string) {
	item.Title, item.Text, item.Conditions = redact(item.Title), redact(item.Text), redact(item.Conditions)
}

func (m *MemoryService) ProjectProfiles(project int64) []db.MemoryIndexConfig {
	items := []db.MemoryIndexConfig{}
	for _, profile := range m.Profiles {
		if profile.Serves(project) {
			items = append(items, memoryIndexConfig(profile))
		}
	}
	return items
}

func (m *MemoryService) IndexBatch(ctx context.Context, project int64, binding string, limit int) (int, error) {
	profile := m.profile(project, binding)
	if !m.VectorReady || profile == nil {
		return 0, db.ErrVectorUnavailable
	}
	config := memoryIndexConfig(profile)
	items, err := m.Store.PendingMemoryEmbeddings(ctx, project, config, limit)
	if err != nil || len(items) == 0 {
		return 0, err
	}
	redact, err := m.ProjectRedactor(ctx, project)
	if err != nil {
		return 0, err
	}
	for i, item := range items {
		redactMemoryContent(&item.Content, redact)
		chunks := memory.Chunks(item.Content)
		vectors := make([][]float32, 0, len(chunks))
		for _, chunk := range chunks {
			call, cancel := context.WithTimeout(ctx, 4*time.Second)
			vec, err := profile.Embed(call, chunk)
			cancel()
			if err != nil {
				return i, err
			}
			vectors = append(vectors, vec)
		}
		if err = m.Store.SaveMemoryEmbeddings(ctx, project, item, config, vectors); err != nil {
			return i, err
		}
	}
	return len(items), nil
}

type MemoryProbe struct {
	Text     string `json:"query"`
	Expected int64  `json:"expected_memory_id,string"`
}

func (m *MemoryService) ActivateIndex(ctx context.Context, project int64, binding string, probes []MemoryProbe) error {
	if len(probes) == 0 || len(probes) > 10 {
		return memory.ErrInvalid
	}
	profile := m.profile(project, binding)
	if !m.VectorReady || profile == nil {
		return db.ErrVectorUnavailable
	}
	settings, err := m.Store.MemorySettings(ctx, project)
	if err != nil {
		return err
	}
	redact, err := m.ProjectRedactor(ctx, project)
	if err != nil {
		return err
	}
	for _, probe := range probes {
		if probe.Expected <= 0 || !memory.BoundedText(strings.TrimSpace(probe.Text), 512) {
			return memory.ErrInvalid
		}
		results, err := m.semantic(ctx, project, redact(probe.Text), profile)
		if err != nil {
			return err
		}
		if len(results) == 0 || results[0].ID != probe.Expected {
			return db.ErrAegissConflict
		}
	}
	return m.Store.ActivateMemoryIndex(ctx, project, memoryIndexConfig(profile), settings)
}

func (m *MemoryService) Recall(ctx context.Context, run db.ProjectRun, goal string) ([]db.Memory, error) {
	exists, err := m.Store.MemoryContextExists(ctx, run)
	if err != nil {
		return nil, err
	}
	if !exists {
		query := []rune(goal)
		for len(string(query)) > 512 {
			query = query[:len(query)-1]
		}
		result, err := m.Search(ctx, run.ProjectID, db.MemoryQuery{Text: string(query)})
		if err != nil {
			return nil, err
		}
		focus, err := m.Store.MemoryRecheckFocus(ctx, run)
		if err != nil {
			return nil, err
		}
		if focus != nil {
			result.Items = slices.DeleteFunc(result.Items, func(hit db.MemoryHit) bool { return hit.ID == focus.ID })
			result.Items = append([]db.MemoryHit{{Memory: *focus}}, result.Items...)
		}
		result.Items = slices.DeleteFunc(result.Items, func(hit db.MemoryHit) bool { return hit.Class == "counterexample" })
		items := result.Items[:min(len(result.Items), 4)]
		if err = m.Store.PinMemoryContext(ctx, run, items); err != nil {
			return nil, err
		}
	}
	return m.Store.RunMemories(ctx, run.ProjectID, run.ID, run.Generation, true)
}

func memoryProjectionPath(project int64) string {
	return filepath.Join("projects", strconv.FormatInt(project, 10), "memory")
}

func (m *MemoryService) WriteProjection(ctx context.Context, project int64) error {
	return m.Store.ProjectMemoryFiles(ctx, project, func(project, version int64, items []db.Memory) error {
		redact, err := m.ProjectRedactor(ctx, project)
		if err != nil {
			return err
		}
		root, err := os.OpenRoot(m.DataDir)
		if err != nil {
			return err
		}
		defer root.Close()
		path := memoryProjectionPath(project)
		if err = root.MkdirAll(filepath.Join(path, "facts"), 0700); err != nil {
			return err
		}
		index := fmt.Sprintf("# Project memory\n\nProjection %d\n\n", version)
		var list strings.Builder
		list.WriteString(index)
		for _, item := range items {
			name := strconv.FormatInt(item.ID, 10) + ".md"
			status := "active"
			switch {
			case item.Conflicted:
				status = "conflicted"
			case item.Retired:
				status = "retired"
			case item.ValidUntil != nil && !item.ValidUntil.After(time.Now()):
				status = "expired"
			}
			title, text, conditions := redact(item.Title), redact(item.Text), redact(item.Conditions)
			_, _ = fmt.Fprintf(&list, "- [#%d](facts/%s) · %s · %s · revision %d\n", item.ID, name, strings.ReplaceAll(title, "\n", " "), status, item.Revision)
			content := fmt.Sprintf("# %s\n\nRevision %d · %s · %s · locked %t\n\n%s\n\n%s\n\nSource SHA-256 %s\n",
				title, item.Revision, item.Class, status, item.Locked, text, conditions, item.SourceDigest)
			if err = writeMemoryFile(root, filepath.Join(path, "facts", name), content); err != nil {
				return err
			}
		}
		return writeMemoryFile(root, filepath.Join(path, "memory.md"), list.String())
	})
}

func writeMemoryFile(root *os.Root, target, contents string) error {
	temp := filepath.Join(filepath.Dir(target), ".projection-"+rand.Text())
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	_, writeErr := file.WriteString(contents)
	if err = errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return root.Rename(temp, target)
}

func (m *MemoryService) readCuratorObservation(ctx context.Context, project, run int64) (*db.CuratorObservation, error) {
	artifact, err := m.Store.GetRunArtifact(ctx, project, run, "memory-observation.json")
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if artifact.Size > 16<<10 {
		return nil, nil
	}
	raw, err := ReadArtifact(m.DataDir, project, run, artifact)
	if err != nil {
		return nil, nil
	}
	var observation db.CuratorObservation
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&observation) != nil || !errors.Is(decoder.Decode(new(any)), io.EOF) || !memory.ValidKey(observation.Key) {
		return nil, nil
	}
	redact, err := m.ProjectRedactor(ctx, project)
	if err != nil {
		return nil, err
	}
	redactMemoryContent(&observation.Content, redact)
	if observation.Content.Validate() != nil || observation.Entity != nil {
		return nil, nil
	}
	return &observation, nil
}

func (m *MemoryService) maintainOnce(ctx context.Context) {
	for _, work := range []func(context.Context) error{
		func(ctx context.Context) error { return m.WriteProjection(ctx, 0) },
		func(ctx context.Context) error {
			return m.Store.CurateMemory(ctx, m.Redactor, m.readCuratorObservation)
		},
	} {
		err := work(ctx)
		if err != nil && !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
			log.Printf("Aegiss memory maintenance: %v", err)
		}
	}
	if !m.VectorReady || len(m.Profiles) == 0 {
		return
	}
	projects, err := m.Store.MemoryEmbeddingProjects(ctx)
	if err != nil {
		return
	}
	for _, profile := range m.Profiles {
		// A configured but unavailable embedding service leaves lexical
		// recall and unrelated runtime work available.
		for _, p := range projects {
			if profile.Serves(p) {
				_, _ = m.IndexBatch(ctx, p, profile.Binding, 1)
			}
		}
	}
}
