package runstore

import (
	"context"
	"testing"
)

func m2Store(t *testing.T) (context.Context, *AegissStore, int64, string) {
	t.Helper()
	ctx, dsn, _ := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	requireP0(t, err)
	t.Cleanup(func() { _ = s.Close() })
	requireP0(t, s.SetInitialPassword(ctx, []byte("fixture")))
	p, err := s.CreateProject(ctx, "tasks", "tasks")
	requireP0(t, err)
	return ctx, s, p.ID, dsn
}

func m3Config() ResearchPlanConfig {
	return testSchedulePlanConfig()
}
