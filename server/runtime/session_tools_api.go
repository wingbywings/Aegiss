package runtimeapi

import (
	"context"
	"net/http"
	"slices"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/skills"
)

// Build metadata from the real tool sets without connecting to a task or domain.
func (a *aegissAPI) roleToolCatalog() []execution.RoleTools {
	planner := agentrt.NewToolSet(nil, "planner")
	planner.SetKillWork(func(int64, string) error { return nil })
	planner.SetSteerWork(func(int64, string) error { return nil })
	planner.SetPauseTask(func(string) error { return nil })
	planner.SetSaveHandoff(func(context.Context, db.TaskHandoff) error { return nil })
	return []execution.RoleTools{
		{Agent: "goals", Tools: agentrt.GoalTools(nil, nil)},
		{Agent: "mainagent", Tools: append(agentrt.NewToolSet(nil, "mainagent").MainAgentTools(), a.mainControlTools(0)...)},
		{Agent: "planner", Tools: planner.PlannerTools()},
		{Agent: "worker", Tools: agentrt.NewToolSet(nil, "worker").WorkerTools()},
		{Agent: "auto", Tools: a.expertTools(0, 0)},
	}
}

func validSessionTools(tools db.SessionTools, catalog []execution.SessionToolChoice) bool {
	available := make(map[string]bool, len(catalog))
	for _, choice := range catalog {
		available[choice.Key] = choice.Unavailable == ""
	}
	for _, key := range tools {
		if !available[key] {
			return false
		}
		delete(available, key)
	}
	return true
}

type sessionToolPanel struct {
	Agent    string                        `json:"agent"`
	Agents   []string                      `json:"agents,omitempty"`
	Tools    db.SessionTools               `json:"tools"`
	Catalog  []execution.SessionToolChoice `json:"catalog"`
	Revision int                           `json:"revision"`
}

func (a *aegissAPI) loadToolCatalog(ctx context.Context, project int64, panel *sessionToolPanel) {
	enabledSkills := map[string]bool{}
	if a.store != nil {
		for _, skillName := range []string{skills.PolymarketName, skills.KalshiName, skills.TetherWDKName} {
			if a.store.AgentHasEnabledSkill(ctx, project, panel.Agent, 0, skillName) {
				enabledSkills[skillName] = true
			}
		}
	}
	panel.Catalog = execution.SessionToolCatalog(panel.Agent, a.roleToolCatalog(), enabledSkills)
	// Expand any previously saved category selections into individual checkboxes.
	if panel.Tools != nil {
		selected := db.SessionTools{}
		for _, choice := range panel.Catalog {
			if choice.Unavailable == "" && panel.Tools.Allows(choice.Key) {
				selected = append(selected, choice.Key)
			}
		}
		panel.Tools = selected
	}
}

func (panel *sessionToolPanel) serve(w http.ResponseWriter, r *http.Request, save func(int, db.SessionTools) error) {
	if r.Method == http.MethodPut {
		expected, ok := aegissExpected(w, r)
		if !ok {
			return
		}
		var req struct {
			Reset bool            `json:"reset"`
			Tools db.SessionTools `json:"tools"`
		}
		if !aegissDecode(w, r, &req) {
			return
		}
		if req.Reset != (req.Tools == nil) || !validSessionTools(req.Tools, panel.Catalog) {
			aegissError(w, 422, "invalid_agent_tool")
			return
		}
		if err := save(expected, req.Tools); err != nil {
			aegissStoreError(w, err)
			return
		}
		panel.Tools, panel.Revision = req.Tools, expected+1
	}
	aegissResource(w, 200, panel.Revision, panel)
}

func (a *aegissAPI) globalTools(w http.ResponseWriter, r *http.Request) {
	key := db.SessionAgentKey(r.PathValue("role"))
	if key == "" {
		aegissError(w, 422, "invalid_agent")
		return
	}
	ctx := r.Context()
	settings, revision, err := a.store.GlobalToolSettings(ctx, key)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	panel := sessionToolPanel{Agent: key, Tools: settings, Revision: revision}
	a.loadToolCatalog(ctx, 0, &panel)
	panel.serve(w, r, func(rev int, tools db.SessionTools) error { return a.store.SaveGlobalTools(ctx, key, rev, tools) })
}

func (a *aegissAPI) sessionTools(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	ctx := r.Context()
	agents, err := a.store.ListChatAgents(ctx, project)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	keys := make([]string, 0, len(agents))
	for _, agent := range agents {
		keys = append(keys, agent.Key)
	}
	key := r.URL.Query().Get("agent")
	if key == "" && r.Method == http.MethodGet {
		if len(keys) == 0 {
			aegissJSON(w, 200, sessionToolPanel{Catalog: []execution.SessionToolChoice{}})
			return
		}
		key = keys[0]
	}
	if !slices.Contains(keys, key) {
		aegissError(w, 422, "invalid_agent")
		return
	}
	settings, revision, err := a.store.SessionToolSettings(ctx, project, key)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	panel := sessionToolPanel{Agent: key, Agents: keys, Tools: settings, Revision: revision}
	a.loadToolCatalog(ctx, project, &panel)
	panel.serve(w, r, func(rev int, tools db.SessionTools) error {
		return a.store.SaveSessionTools(ctx, project, rev, key, tools)
	})
}
