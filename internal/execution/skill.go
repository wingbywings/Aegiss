package execution

import (
	"bytes"
	"context"
	"errors"
	"strconv"
	"strings"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/resource"
	"github.com/wingbywings/Aegiss/internal/taskplan"
)

var errSkillUnavailable = errors.New("the selected skill review is no longer available")

type activeSkill struct {
	id       int64
	builtin  bool
	manifest resource.SkillManifest
	guidance string
}

func (e Engine) resolveSkill(ctx context.Context, project int64, agent string, ref *taskplan.SkillRef) (activeSkill, error) {
	id, err := strconv.ParseInt(ref.ID, 10, 64)
	if err != nil || id <= 0 || project <= 0 || ref.ID != strconv.FormatInt(id, 10) {
		return activeSkill{}, errSkillUnavailable
	}
	item, err := e.Store.AgentSkill(ctx, project, agent, 0, id)
	if err != nil || item.ReviewState != "enabled" || item.SHA256 != ref.Digest || item.ReviewRevision != ref.Revision ||
		len(item.Manifest.CheckDependencies(true)) != 0 {
		return activeSkill{}, errSkillUnavailable
	}
	guidance, err := ReadSkillGuidance(ctx, e.Store, e.DataDir, item)
	if err != nil {
		return activeSkill{}, errSkillUnavailable
	}
	return activeSkill{id: item.ID, builtin: item.Builtin, manifest: item.Manifest, guidance: guidance}, nil
}

// ReadSkillGuidance verifies content against the reviewed package identity.
func ReadSkillGuidance(ctx context.Context, store *db.AegissStore, dataDir string, item db.SkillCandidate) (string, error) {
	if item.Builtin {
		pkg, ok := item.BuiltinPackage()
		if !ok {
			return "", errSkillUnavailable
		}
		return pkg.Guidance, nil
	}
	raw, source, err := store.SkillArchive(ctx, item)
	if err != nil {
		return "", err
	}
	if source > 0 {
		upload, path, err := store.GetProjectUpload(ctx, source, item.UploadID)
		if err != nil || upload.SHA256 != item.SHA256 {
			return "", errSkillUnavailable
		}
		raw, err = ReadProjectUpload(dataDir, source, path, upload, resource.MaxSkillArchive)
		if err != nil {
			return "", err
		}
	}
	return resource.SkillGuidance(raw)
}

// Default guidance is advisory. Only an explicit task pin restricts the
// operation set, and an explicit selection always takes precedence.
func (p layerPlanner) planningSkill(ctx context.Context, project int64, role db.AgentRole, def taskplan.Definition) (activeSkill, error) {
	if def.Skill != nil {
		item, err := p.engine.Store.AgentSkill(ctx, project, role.SkillAgentKey(), 0, p.skill.id)
		if err != nil || item.ReviewState != "enabled" || item.ReviewRevision != def.Skill.Revision || item.SHA256 != def.Skill.Digest {
			return activeSkill{}, errSkillUnavailable
		}
		return p.skill, nil
	}
	if def.App != nil || project <= 0 || p.engine.Store == nil || !role.Allows("use_skill") ||
		!playwrightTask(def.Goal+"\n"+def.Description) {
		return activeSkill{}, nil
	}
	item, err := p.engine.Store.EnabledBuiltinSkill(ctx, project, role, "playwright-cli")
	if err != nil {
		return activeSkill{}, nil
	}
	pkg, ok := item.BuiltinPackage()
	if !ok {
		return activeSkill{}, nil
	}
	return activeSkill{id: item.ID, guidance: pkg.Guidance}, nil
}

func playwrightTask(goal string) bool {
	goal = strings.ToLower(goal)
	for _, term := range []string{"playwright", "browser automation", "browser test", "浏览器自动化", "网页自动化", "浏览器测试", "网页测试", "使用浏览器", "浏览器访问", "打开网页", "browse the web", "use the browser"} {
		if strings.Contains(goal, term) {
			return true
		}
	}
	return false
}

func (a activeSkill) allows(step taskplan.Step) bool {
	for _, ref := range a.manifest.Requires {
		if ref.Kind == "file" && ref.Name == step.Operation && step.Capability != nil &&
			ref.Version == step.Capability.Version && ref.Digest == step.Capability.Digest {
			return true
		}
	}
	return false
}

func validateSkillPlan(definition taskplan.Definition, steps []taskplan.Step, skill activeSkill) ([]taskplan.Step, error) {
	resolved, err := taskplan.Validate(definition, steps)
	if err != nil || definition.Skill == nil {
		return resolved, err
	}
	for _, step := range resolved {
		if !skill.allows(step) {
			return nil, errors.New("step is outside the reviewed skill's file capability dependencies")
		}
	}
	return resolved, nil
}

// An oversized payload can drop optional guidance. Count only guides actually
// delivered in a real model call. Explicit pins are recorded at resolution.
func (p layerPlanner) recordGuidance(ctx context.Context, session db.AgentSession, skill activeSkill, payload []byte) error {
	if skill.id == 0 || p.skill.id != 0 || !bytes.Contains(payload, []byte(`"skill_guidance":`)) {
		return nil
	}
	return p.engine.Store.RecordSkillLoad(ctx, *p.claim, session, skill.id, false)
}

func (p *layerPlanner) loadPinned(ctx context.Context, project int64, session db.AgentSession, ref *taskplan.SkillRef) error {
	skill, err := BoundTool(ctx, session.Role, "use_skill", func() (activeSkill, error) {
		return p.engine.resolveSkill(ctx, project, session.Role.SkillAgentKey(), ref)
	})
	if err != nil {
		return err
	}
	p.skill = skill
	if p.claim != nil {
		return p.engine.Store.RecordSkillLoad(ctx, *p.claim, session, skill.id, true)
	}
	return nil
}
