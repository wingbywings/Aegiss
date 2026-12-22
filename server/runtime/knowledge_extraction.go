package runtimeapi

import (
	"context"
	"log"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/agentrt"
	"github.com/wingbywings/Aegiss/internal/execution"
)

func (s *LiveEngine) RunKnowledgeExtractions(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.extractOnce(ctx); err != nil && ctx.Err() == nil {
				log.Printf("[memory] extraction: %s", draftFailureReason(err))
			}
		}
	}
}

func (s *LiveEngine) extractOnce(ctx context.Context) (err error) {
	engine := s.engine.Load()
	job, err := s.store.ClaimExtraction(ctx, 2*engine.ModelCallTimeout())
	if err != nil || job == nil {
		return err
	}
	defer func() {
		if err != nil {
			if e := s.store.FailExtraction(ctx, job); e != nil && ctx.Err() == nil {
				log.Printf("[memory] extraction retry: %v", e)
			}
		}
	}()
	call, cancel := context.WithTimeout(ctx, 2*engine.ModelCallTimeout())
	defer cancel()
	call, provider, clean, thinking, err := memoryAgent(call, engine, job.Project)
	if err != nil {
		return err
	}
	in, err := s.store.ExtractionInput(execution.WithTaskReports(call, engine.DataDir, engine.Sandbox), job, clean)
	if err != nil {
		return err
	}
	var proposals []db.ExtractionProposal
	if len(in.Materials) > 0 && in.Fingerprint() != job.Fingerprint {
		proposals, err = agentrt.ExtractKnowledge(call, provider, in, thinking)
		if err == nil && in.NeedsRefinement(proposals) {
			proposals, err = agentrt.RefineExtraction(call, provider, in, proposals, thinking, clean)
		}
		if err != nil {
			return err
		}
	}
	return s.store.CompleteExtraction(call, job, in, proposals, clean)
}
