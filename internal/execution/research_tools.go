package execution

import (
	"context"
	"encoding/json"

	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
)

func (c AssemblyConfig) researchTools() []actool.CoreTool {
	if c.Store == nil || c.TaskID <= 0 || c.ProjectID <= 0 {
		return nil
	}
	if _, err := c.Store.ResearchPeriodByTask(context.Background(), c.ProjectID, c.TaskID); err != nil {
		return nil
	}
	return []actool.CoreTool{c.researchContextTool(), c.researchSubmitTool(), c.researchStatusTool(), c.knowledgeCiteTool()}
}

func (c AssemblyConfig) researchContextTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        "research_context",
		Description: "Read the frozen input for this continuous research period, including inherited products, metrics, sources, previous snapshot and allowed changes. Use current_dependencies for the active revision. Do not substitute another version.",
		Schema:      map[string]any{"type": "object", "properties": map[string]any{}},
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: func(ctx context.Context, _ json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			period, err := c.Store.ResearchPeriodByTask(ctx, c.ProjectID, c.TaskID)
			if err != nil {
				return actool.Errorf("This task is not a continuous research period"), nil
			}
			if err = c.Store.RecheckResearchSource(ctx, c.ProjectID, period.ID); err != nil {
				return actool.Errorf("Source version is withdrawn or unavailable. Ask the operator to choose another version."), nil
			}
			raw, _ := json.Marshal(period)
			return actool.Text(string(raw)), nil
		},
	})
}

func (c AssemblyConfig) researchSubmitTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        "research_submit",
		Description: "Submit competitor_tracking_v1 JSON for this period. The server validates structure, receipts and current revision. Use research_status to read errors and rework.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{
			"data": map[string]any{"type": "object"},
		}, "required": []string{"data"}},
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var req struct {
				Data json.RawMessage `json:"data"`
			}
			if json.Unmarshal(in, &req) != nil || len(req.Data) == 0 {
				return actool.Errorf("Provide data as a competitor_tracking_v1 object"), nil
			}
			version, validation, err := c.Store.SubmitResearch(ctx, c.ProjectID, c.TaskID, req.Data)
			if err != nil && version == nil {
				return actool.Errorf("Submit failed"), nil
			}
			raw, _ := json.Marshal(map[string]any{"version": version, "validation": validation})
			return actool.Text(string(raw)), nil
		},
	})
}

func (c AssemblyConfig) researchStatusTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        "research_status",
		Description: "Read the latest structured result, validation issues, baseline blockers and deterministic diff against the frozen previous baseline.",
		Schema:      map[string]any{"type": "object", "properties": map[string]any{}},
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: func(ctx context.Context, _ json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			period, err := c.Store.ResearchPeriodByTask(ctx, c.ProjectID, c.TaskID)
			if err != nil {
				return actool.Errorf("This task is not a continuous research period"), nil
			}
			latest, err := c.Store.LatestResearchVersion(ctx, c.ProjectID, period.ID)
			out := map[string]any{"period": period}
			if err == nil {
				out["version"] = latest
				if period.PreviousBaselineVersionID != nil {
					if diff, diffErr := c.Store.DiffResearchVersions(ctx, c.ProjectID, *period.PreviousBaselineVersionID, latest.ID); diffErr == nil {
						out["diff"] = diff
					}
				}
			}
			raw, _ := json.Marshal(out)
			return actool.Text(string(raw)), nil
		},
	})
}

func (c AssemblyConfig) knowledgeCiteTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:        "knowledge_cite",
		Description: "Record that a specific knowledge version was actually cited by a conclusion or fact. Recalled context is not a citation.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{
			"version_id": map[string]string{"type": "integer"},
			"conclusion": map[string]string{"type": "string"},
			"fact_id":    map[string]string{"type": "integer"},
			"goal_id":    map[string]string{"type": "integer"},
			"reason":     map[string]string{"type": "string"},
		}, "required": []string{"version_id", "conclusion"}},
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.Allowed()
		},
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var req db.KnowledgeFeedbackInput
			if json.Unmarshal(in, &req) != nil || req.VersionID <= 0 {
				return actool.Errorf("version_id and conclusion are required"), nil
			}
			req.ProjectID, req.ExplorationID, req.Operator = c.ProjectID, c.TaskID, c.AgentRole
			if period, err := c.Store.ResearchPeriodByTask(ctx, c.ProjectID, c.TaskID); err == nil {
				req.SeriesID, req.PeriodID = period.SeriesID, period.ID
			}
			item, err := c.Store.CiteKnowledge(ctx, req)
			if err != nil {
				return actool.Errorf("Citation rejected"), nil
			}
			raw, _ := json.Marshal(item)
			return actool.Text(string(raw)), nil
		},
	})
}
