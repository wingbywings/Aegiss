package runtimeapi

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"time"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/llmpool"
	"github.com/wingbywings/Aegiss/llmrec"
)

var (
	errMemoryRole   = errors.New("missing memory role")
	errMemoryLocked = errors.New("locked memory model unavailable")
	errMemoryModel  = errors.New("no memory model configured")
)

// Resolve the same live pool for settings, drafts and audits. Building the pool
// checks local configuration and fallback eligibility without sending a prompt.
func memoryModel(ctx context.Context, engine *execution.Engine) (*llmpool.Pool, error) {
	role, err := engine.Store.GlobalRole(ctx, "memory")
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errMemoryRole
	}
	if err != nil {
		return nil, err
	}
	pool, _ := engine.ResolveLLMPool(ctx, role)
	if pool == nil {
		if role.Locked {
			return nil, errMemoryLocked
		}
		return nil, errMemoryModel
	}
	return pool, nil
}

func memoryDependencyCode(err error) string {
	switch err {
	case errMemoryRole:
		return "memory_role_missing"
	case errMemoryLocked:
		return "memory_locked_model_unavailable"
	case errMemoryModel:
		return "no_llm_configured"
	}
	return ""
}

// Drafting and audits share the same live role, lock/fallback policy, redaction
// and usage attribution. Neither call receives tools or conversation history from other agents.
func memoryAgent(ctx context.Context, engine *execution.Engine, p int64) (context.Context, llm.Provider, func(string) string, string, error) {
	provider, err := memoryModel(ctx, engine)
	if err != nil {
		return ctx, nil, nil, "", err
	}
	thinking := "disabled"
	if role, roleErr := engine.Store.GlobalRole(ctx, "memory"); roleErr == nil {
		thinking = db.RequestThinking(role.ThinkingDisabled)
	}
	var clean func(string) string
	if engine.ProjectRedactor != nil {
		clean, err = engine.ProjectRedactor(ctx, p)
		if err != nil {
			return ctx, nil, nil, "", err
		}
	}
	return llmrec.WithAttribution(ctx, llmrec.Attribution{ProjectID: p, Worker: "memory"}), provider, clean, thinking, nil
}

// RunKnowledgeAudits runs one audit batch at a time for the lifetime of the server.
func (s *LiveEngine) RunKnowledgeAudits(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if err := s.store.ScheduleAudits(ctx, now); err != nil && ctx.Err() == nil {
				log.Printf("[memory] scheduling checks: %v", err)
			}
			if err := s.auditOnce(ctx); err != nil && ctx.Err() == nil && !errors.Is(err, db.ErrAegissStale) {
				log.Printf("[memory] processing checks: %v", err)
			}
		}
	}
}

func (s *LiveEngine) stopProjectAudit(project int64) {
	s.auditMu.Lock()
	defer s.auditMu.Unlock()
	if s.auditProject == project && s.cancelAudit != nil {
		s.cancelAudit()
	}
}

func (s *LiveEngine) auditOnce(ctx context.Context) error {
	engine := s.engine.Load()
	// A disable that invalidates the lease during claim must also see the
	// cancellation handle. Never hold this lock during inference.
	s.auditMu.Lock()
	b, err := s.store.ClaimAudit(ctx, engine.ModelCallTimeout())
	if err != nil || b == nil {
		s.auditMu.Unlock()
		return err
	}
	call, cancel := context.WithTimeout(ctx, engine.ModelCallTimeout())
	s.auditProject, s.cancelAudit = b.Project, cancel
	s.auditMu.Unlock()
	defer func() {
		cancel()
		s.auditMu.Lock()
		s.auditProject, s.cancelAudit = 0, nil
		s.auditMu.Unlock()
	}()
	call, provider, clean, thinking, err := memoryAgent(call, engine, b.Project)
	var results []db.AuditResult
	if err == nil {
		results, err = agentrt.AuditKnowledge(call, provider, b.Pairs, clean, thinking)
	}
	if errors.Is(call.Err(), context.Canceled) {
		return nil
	}
	if err != nil {
		log.Printf("[memory] audit failed for domain %d: %s", b.Project, draftFailureReason(err))
		return s.store.FailAudit(ctx, b)
	}
	return s.store.CompleteAudit(ctx, b, results)
}
