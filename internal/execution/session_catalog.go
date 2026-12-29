package execution

import (
	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/kalshi"
	"github.com/wingbywings/Aegiss/internal/polymarket"
	"github.com/wingbywings/Aegiss/internal/wdk"
	"github.com/wingbywings/Aegiss/internal/webfetch"
	"github.com/wingbywings/Aegiss/internal/websearch"
	"github.com/wingbywings/Aegiss/skills"
)

// SessionToolChoice contains only model-facing metadata, never executable
// definitions, connection settings or credentials.
type SessionToolChoice struct {
	Key           string   `json:"key"`
	Name          string   `json:"name"`
	Group         string   `json:"group"`
	Description   string   `json:"description,omitempty"`
	Unavailable   string   `json:"unavailable,omitempty"`
	SupportedBy   []string `json:"supported_by,omitempty"`
	DefaultOff    bool     `json:"default_off,omitempty"`
	RequiredSkill string   `json:"required_skill,omitempty"`
}

// SkillToolDefaultOff reports skill-gated tools that stay disabled when the
// agent follows defaults (even after linking the required skill).
func SkillToolDefaultOff(name string) bool {
	return polymarket.IsDefaultOff(name) || kalshi.IsDefaultOff(name) || wdk.IsDefaultOff(name)
}

// MainAgentDefaultOff reports workspace tools that stay available for explicit
// grants but are excluded from the Main session defaults.
func MainAgentDefaultOff(name string) bool {
	switch name {
	case "Write", "Edit", "MultiEdit", "Bash", "sleep", "WebFetch", "web_search", "TodoWrite":
		return true
	default:
		return false
	}
}

// SessionToolAllowed applies a saved selection, or the role defaults when the
// selection is nil.
func SessionToolAllowed(selection db.SessionTools, role, name string) bool {
	if selection != nil {
		return selection.Allows(name)
	}
	if role == "mainagent" && MainAgentDefaultOff(name) {
		return false
	}
	if SkillToolDefaultOff(name) {
		return false
	}
	return true
}

func hostToolNames(tools []actool.CoreTool) map[string]bool {
	names := map[string]bool{
		"playwright_cli": true, "Skill": true, "TodoWrite": true, "Compress": true, "domain_library": true, proposeTool: true, knowledgeToolName: true,
		"research_context": true, "research_submit": true, "research_status": true, "knowledge_cite": true,
		polymarket.MarketToolName: true, polymarket.PortfolioToolName: true, polymarket.TradeToolName: true,
		kalshi.MarketToolName: true, kalshi.PortfolioToolName: true, kalshi.TradeToolName: true,
		websearch.ToolName: true, actool.SearchExtraToolsName: true, actool.ExecuteExtraToolName: true,
	}
	for name := range nativeSkills {
		names[name] = true
	}
	for _, t := range tools {
		names[t.Name()] = true
	}
	return names
}

// RoleTools describes the task or platform operations a particular agent provides.
type RoleTools struct {
	Agent string
	Tools []actool.CoreTool
}

// SessionToolCatalog lists the union of all live session tools. A tool's presence
// in this catalog does not grant the selected agent access to another role's handlers.
func SessionToolCatalog(role string, roles []RoleTools, enabledSkills map[string]bool) []SessionToolChoice {
	var out []SessionToolChoice
	byKey := map[string]int{}
	for _, group := range roles {
		for _, tool := range group.Tools {
			key := tool.Name()
			i, found := byKey[key]
			if !found {
				i = len(out)
				byKey[key] = i
				out = append(out, SessionToolChoice{Key: key, Name: key, Group: "role", Description: tool.Description(), Unavailable: "role"})
			}
			item := &out[i]
			item.SupportedBy = append(item.SupportedBy, group.Agent)
			if group.Agent == role {
				item.Unavailable = ""
				// The expert and planner implement get_worker_trace differently.
				item.Description = tool.Description()
			}
		}
	}

	browser := browserTool(false)
	choice := SessionToolChoice{Key: browser.Name, Name: browser.Name, Group: "role", Description: browser.Description + " 需授权内置 playwright-cli 技能。", SupportedBy: []string{"worker"}}
	if role != "worker" {
		choice.Unavailable = "role"
	}
	out = append(out, choice)
	// The decomposition pass only hosts its own built-ins and granted skills and MCP services.
	common := ""
	if role == "goals" {
		common = "role"
	}
	add := func(group string, tools ...actool.CoreTool) {
		for _, tool := range tools {
			choice := SessionToolChoice{Key: tool.Name(), Name: tool.Name(), Group: group, Description: tool.Description(), Unavailable: common}
			if role == "mainagent" && MainAgentDefaultOff(tool.Name()) {
				choice.DefaultOff = true
			}
			out = append(out, choice)
		}
	}
	base := append(actool.DefaultTools(), webfetch.New(actool.WebFetchConfig{}), websearch.New(nil), actool.NewTodoStore().Tool())
	add("workspace", base...)
	cfg := AssemblyConfig{}
	add("domain", cfg.libraryTool(), cfg.knowledgeTool())
	add("domain", cfg.proposalTool())
	out[len(out)-1].SupportedBy = []string{"planner", "worker"}
	if role != "worker" && role != "planner" {
		out[len(out)-1].Unavailable = "role"
	}
	compress := SessionToolChoice{Key: "Compress", Name: "Compress", Group: "workspace", Unavailable: common}
	out = append(out, compress)
	// Skill-gated layered Polymarket tools (require linking the built-in polymarket skill first).
	for _, meta := range polymarket.CatalogMeta() {
		unavailable := ""
		if role == "goals" || role == "memory" {
			unavailable = "role"
		} else if !enabledSkills[skills.PolymarketName] {
			unavailable = "skill"
		}
		out = append(out, SessionToolChoice{
			Key:           meta.Name,
			Name:          meta.Name,
			Group:         "skill",
			Description:   meta.Description,
			Unavailable:   unavailable,
			DefaultOff:    meta.DefaultOff,
			RequiredSkill: skills.PolymarketName,
		})
	}
	// Skill-gated layered Kalshi tools (require linking the built-in kalshi skill first).
	for _, meta := range kalshi.CatalogMeta() {
		unavailable := ""
		if role == "goals" || role == "memory" {
			unavailable = "role"
		} else if !enabledSkills[skills.KalshiName] {
			unavailable = "skill"
		}
		out = append(out, SessionToolChoice{
			Key:           meta.Name,
			Name:          meta.Name,
			Group:         "skill",
			Description:   meta.Description,
			Unavailable:   unavailable,
			DefaultOff:    meta.DefaultOff,
			RequiredSkill: skills.KalshiName,
		})
	}
	for _, meta := range wdk.CatalogMeta() {
		unavailable := ""
		if role == "goals" || role == "memory" {
			unavailable = "role"
		} else if !enabledSkills[skills.TetherWDKName] {
			unavailable = "skill"
		}
		out = append(out, SessionToolChoice{
			Key:           meta.Name,
			Name:          meta.Name,
			Group:         "skill",
			Description:   meta.Description,
			Unavailable:   unavailable,
			DefaultOff:    meta.DefaultOff,
			RequiredSkill: skills.TetherWDKName,
		})
	}
	// These two entry points appear as a pair when a deferred tool is loaded.
	for _, tool := range []actool.CoreTool{actool.NewSearchExtraTools(nil, nil), actool.NewExecuteExtraTool(nil, nil)} {
		out = append(out, SessionToolChoice{Key: tool.Name(), Name: tool.Name(), Description: tool.Description(), Group: "automatic", Unavailable: "automatic"})
	}
	return out
}
