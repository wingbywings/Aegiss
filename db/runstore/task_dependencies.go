package runstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	ErrArtifactKind          = errors.New("artifact_kind_mismatch")
	ErrDependencyInvalid     = errors.New("invalid_dependencies")
	ErrDependencyUnavailable = errors.New("dependency_unavailable")
	ErrDependencyImport      = errors.New("dependency_import_failed")
)

// Only version IDs and the operator's choices cross the request boundary.
type DependencyChoice struct {
	ArtifactID int64 `json:"artifact_id"`
	Import     bool  `json:"import"`
	Inherit    bool  `json:"inherit"`
	Latest     bool  `json:"latest"`
}

type TaskDependency struct {
	DependencyChoice
	Name          string `json:"name"`
	SourceTask    *int64 `json:"source_task,omitempty"`
	SourcePath    string `json:"source_path"`
	Version       int    `json:"version"`
	Digest        string `json:"sha256"`
	Size          int    `json:"size"`
	WorkspacePath string `json:"workspace_path,omitempty"`
}

func dependencyFilename(d TaskDependency) string {
	name := path.Base(d.SourcePath)
	if name == "." || name == "/" || name == ".." || name == "" {
		name = "artifact"
	}
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune("/\\:", r) {
			return '_'
		}
		return r
	}, strings.TrimSpace(name))
	// Never take a directory from the source or let a name become a dotfile.
	for len(name) > 210 {
		_, n := utf8.DecodeRuneInString(name)
		name = name[n:]
	}
	return fmt.Sprintf("dep-%d-%s", d.ArtifactID, name)
}

// Lock live versions through the workspace install and DB commit. Version
// allocation is by project and name. Also restrict latest to the same producer.
func resolveDependencies(ctx context.Context, tx *sql.Tx, project int64, choices []DependencyChoice, inherited bool) ([]TaskDependency, error) {
	if len(choices) > 16 {
		return nil, ErrDependencyInvalid
	}
	var deps []TaskDependency
	seen := map[int64]bool{}
	total := 0
	for _, c := range choices {
		if c.ArtifactID < 1 || c.Latest && !c.Inherit {
			return nil, ErrDependencyInvalid
		}
		var a DomainArtifact
		err := tx.QueryRowContext(ctx, `SELECT `+domainFields+` FROM public.domain_artifacts a JOIN public.domain_artifacts original
 ON original.project_id=a.project_id AND original.id=$2 AND original.name=a.name
 AND a.source_task IS NOT DISTINCT FROM original.source_task AND a.is_material=original.is_material AND a.kind=original.kind
 WHERE a.project_id=$1 AND a.withdrawn_at IS NULL AND (a.id=original.id OR ($3 AND a.version>original.version))
 ORDER BY a.version DESC LIMIT 1 FOR SHARE OF a`, project, c.ArtifactID, inherited && c.Latest).Scan(a.fields()...)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrDependencyUnavailable
		}
		if err != nil {
			return nil, err
		}
		if seen[a.ID] {
			return nil, ErrDependencyInvalid
		}
		// Older frozen versions predate the type rules. Replay their original
		// copy/reference choice without mutating the historical manifest.
		if !inherited && c.Import != (a.Kind == ArtifactFile) {
			return nil, ErrArtifactKind
		}
		seen[a.ID] = true
		c.ArtifactID = a.ID
		d := TaskDependency{DependencyChoice: c, Name: a.Name, SourceTask: a.Task, SourcePath: a.Path, Version: a.Version, Digest: a.Digest, Size: a.Size}
		if c.Import {
			total += a.Size
			if total > 64<<20 {
				return nil, ErrDependencyInvalid
			}
			d.WorkspacePath = dependencyFilename(d)
		}
		deps = append(deps, d)
	}
	return deps, nil
}

// Inherit the selected source version's manifest, never ambient tool
// history, ad hoc file changes, or other tasks' workspace contents.
func inheritedDependencies(ctx context.Context, tx *sql.Tx, project, version int64) ([]TaskDependency, error) {
	var raw []byte
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(v.input_dependencies,p.frozen_input->'dependencies','[]'::jsonb) FROM public.research_versions v JOIN public.research_periods p ON p.id=v.period_id WHERE v.project_id=$1 AND v.id=$2`, project, version).Scan(&raw); err != nil {
		return nil, err
	}
	var previous []TaskDependency
	if err := json.Unmarshal(raw, &previous); err != nil {
		return nil, err
	}
	var choices []DependencyChoice
	for _, d := range previous {
		if d.Inherit {
			choices = append(choices, d.DependencyChoice)
		}
	}
	return resolveDependencies(ctx, tx, project, choices, true)
}

func installTaskInputs(ctx context.Context, tx *sql.Tx, exp *Exploration, deps []TaskDependency, b *TaskFileBatch) error {
	return saveTaskInputs(ctx, tx, exp, deps, deps, b)
}

func saveTaskInputs(ctx context.Context, tx *sql.Tx, exp *Exploration, deps, copies []TaskDependency, b *TaskFileBatch) error {
	if len(deps) > 0 || len(exp.Dependencies) > 0 {
		if deps == nil {
			deps = []TaskDependency{}
		}
		raw, err := json.Marshal(deps)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE public.explorations SET dependencies=$2 WHERE id=$1`, exp.ID, raw); err != nil {
			return err
		}
		exp.Dependencies = deps
		for _, d := range deps {
			if d.Import {
				continue
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO public.domain_references AS r(project_id,exploration_id,artifact_id) VALUES($1,$2,$3)
   ON CONFLICT(project_id,exploration_id,artifact_id) DO UPDATE SET unpinned_at=NULL,created_at=now() WHERE r.unpinned_at IS NOT NULL`, exp.ProjectID, exp.ID, d.ArtifactID); err != nil {
				return err
			}
		}
	}
	return installArtifactCopies(ctx, tx, exp, copies, b)
}

// This part of an import never changes dependencies, pins or task execution.
func installArtifactCopies(ctx context.Context, tx *sql.Tx, exp *Exploration, copies []TaskDependency, b *TaskFileBatch) error {
	paths := map[int64]string{}
	for _, d := range copies {
		if !d.Import {
			continue
		}
		if b == nil || b.Stage == nil || b.Install == nil {
			return ErrDependencyImport
		}
		var body []byte
		if err := tx.QueryRowContext(ctx, `SELECT content FROM public.domain_artifacts a WHERE project_id=$1 AND id=$2 AND withdrawn_at IS NULL AND `+ordinaryArtifactSQL, exp.ProjectID, d.ArtifactID).Scan(&body); err != nil {
			return err
		}
		if len(body) != d.Size || fmt.Sprintf("%x", sha256.Sum256(body)) != d.Digest {
			return ErrDependencyUnavailable
		}
		if err := b.Stage(d.WorkspacePath, body); err != nil {
			return fmt.Errorf("%w: %w", ErrDependencyImport, err)
		}
		paths[d.ArtifactID] = d.WorkspacePath
		b.Files = append(b.Files, TaskFile{Path: d.WorkspacePath, Size: d.Size, Type: "application/octet-stream", ArtifactID: d.ArtifactID, Digest: d.Digest})
	}
	if len(paths) > 0 {
		raw, err := json.Marshal(paths)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE public.explorations SET artifact_imports=artifact_imports || $2::jsonb WHERE id=$1`, exp.ID, raw); err != nil {
			return err
		}
	}
	if b != nil && len(b.Files) > 0 {
		if err := b.install(ctx, tx, exp.ID); err != nil {
			if len(copies) > 0 {
				return fmt.Errorf("%w: %w", ErrDependencyImport, err)
			}
			return err
		}
	}
	return nil
}

// ArtifactChange distinguishes a local copy from an explicit task dependency.
// Existing dependencies may have their inheritance policy changed without
// recopying a workspace file or discarding other selections.
type ArtifactChange struct {
	DependencyChoice
	Dependency bool `json:"dependency"`
}

func planArtifactChanges(ctx context.Context, tx *sql.Tx, e *Exploration, changes []ArtifactChange, b *TaskFileBatch) (deps, copies []TaskDependency, changed bool, err error) {
	if len(changes) == 0 || len(changes) > 16 || b == nil {
		return nil, nil, false, ErrDependencyInvalid
	}
	choices := make([]DependencyChoice, len(changes))
	for i, c := range changes {
		if (!c.Dependency && !c.Import) || (c.Inherit && (!c.Dependency || e.ResearchPeriod == 0)) {
			return nil, nil, false, ErrDependencyInvalid
		}
		choices[i] = c.DependencyChoice
	}
	selected, err := resolveDependencies(ctx, tx, e.ProjectID, choices, false)
	if err != nil {
		return nil, nil, false, err
	}
	var raw []byte
	if err = tx.QueryRowContext(ctx, `SELECT artifact_imports FROM public.explorations WHERE id=$1`, e.ID).Scan(&raw); err != nil {
		return nil, nil, false, err
	}
	var paths map[int64]string
	if err = json.Unmarshal(raw, &paths); err != nil {
		return nil, nil, false, err
	}
	deps = append(deps, e.Dependencies...)
	for i, d := range selected {
		if d.Import && (paths[d.ArtifactID] != d.WorkspacePath || b.Present == nil || !b.Present(d.WorkspacePath)) {
			copies = append(copies, d)
			changed = true
		}
		if !changes[i].Dependency {
			continue
		}
		index := slices.IndexFunc(deps, func(old TaskDependency) bool { return old.ArtifactID == d.ArtifactID })
		if index < 0 {
			deps = append(deps, d)
			changed = true
		} else if deps[index].DependencyChoice != d.DependencyChoice {
			deps[index] = d
			changed = true
		}
	}
	total := 0
	for _, d := range deps {
		if d.Import {
			total += d.Size
		}
	}
	if len(deps) > 16 || total > 64<<20 {
		return nil, nil, false, ErrDependencyInvalid
	}
	return deps, copies, changed, nil
}
