package runstore

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"
)

func TestResearchListPageAndDelete(t *testing.T) {
	ctx, s, project, _ := m2Store(t)
	var ids []int64
	for i := 1; i <= 12; i++ {
		series, _, _, err := s.CreateResearch(ctx, ResearchStart{
			ProjectID: project, Title: fmt.Sprintf("series-%d", i), Scope: m2Scope(1), Paused: true,
			DraftTimezone: "UTC", Interval: &ResearchInterval{Unit: "days", Every: 3, At: "09:00"},
		})
		requireP0(t, err)
		ids = append(ids, series.ID)
	}
	page, total, err := s.ListResearchPage(ctx, project, 0, 10)
	requireP0(t, err)
	if total != 12 || len(page) != 10 || page[0].ID != ids[11] || page[9].ID != ids[2] {
		t.Fatalf("first page %#v total=%d", page, total)
	}
	page, total, err = s.ListResearchPage(ctx, project, 1, 10)
	requireP0(t, err)
	if total != 12 || len(page) != 2 || page[0].ID != ids[1] || page[1].ID != ids[0] {
		t.Fatalf("second page %#v total=%d", page, total)
	}
	all, err := s.ListResearch(ctx, project)
	requireP0(t, err)
	if len(all) != 12 {
		t.Fatal(len(all))
	}

	openSeries, _, openTask, err := s.CreateResearch(ctx, ResearchStart{ProjectID: project, Title: "running", Scope: m2Scope(1)})
	requireP0(t, err)
	if err = s.DeleteResearchSeries(ctx, project, openSeries.ID); err == nil {
		t.Fatal("deleted a series with a running task")
	} else {
		var blockers DeletionBlockers
		if !errors.As(err, &blockers) || len(blockers) != 1 || blockers[0].Task != openTask.ID {
			t.Fatal(err)
		}
	}

	target := ids[0]
	requireP0(t, s.DeleteResearchSeries(ctx, project, target))
	if _, err = s.ResearchSeries(ctx, project, target); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("series remained", err)
	}
	var periods, versions, plans, tasks int
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT count(*) FROM public.research_periods WHERE series_id=$1`, target).Scan(&periods))
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT count(*) FROM public.research_versions WHERE series_id=$1`, target).Scan(&versions))
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT count(*) FROM public.research_plans WHERE series_id=$1`, target).Scan(&plans))
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT count(*) FROM public.explorations WHERE project_id=$1`, project).Scan(&tasks))
	if periods != 0 || versions != 0 || plans != 0 || tasks != 13 {
		t.Fatalf("leftover periods=%d versions=%d plans=%d tasks=%d", periods, versions, plans, tasks)
	}
	if err = s.DeleteResearchSeries(ctx, project, target); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	remain, err := s.ListResearch(ctx, project)
	requireP0(t, err)
	if len(remain) != 12 {
		t.Fatal(len(remain))
	}
}
