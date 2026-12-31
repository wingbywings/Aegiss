package runtimeapi

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
)

func TestPublishDeliverySnapshotHTTP(t *testing.T) {
	ctx, s, p := m3RuntimeFixture(t)
	engine := execution.Engine{Store: s, DataDir: t.TempDir(), LLMLimiters: execution.NewLimiterCache()}
	live := NewLiveEngine(s, engine, nil)
	defer live.Shutdown()
	h := NewAegissHandler(engine, "test", nil, ResourceBindings{Live: live})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	digest := sha256.Sum256([]byte("test-session"))
	must(s.SaveSession(ctx, digest[:], time.Now().Add(time.Hour)))

	exp, err := s.CreateExploration(ctx, p.Project, nil, "publish snapshot", "deliver report", 1, 0)
	must(err)
	graph := s.ExplorationGraph(exp.ID)
	goal, err := graph.AddNode(ctx, db.NodeKindGoal, map[string]any{"summary": "write report"}, 1, "open", "user")
	must(err)
	fact, err := graph.AddNode(ctx, db.NodeKindFact, map[string]any{"summary": "delivered", "evidence": "snapshot", "confidence": "observed"}, 0, "confirmed", "w1")
	must(err)

	body := []byte("# snapshot report\nfrom delivery\n")
	sum := sha256.Sum256(body)
	dsn := os.Getenv("AEGISS_INTEGRATION_DSN")
	name := "aegiss_rt_" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "_"))
	if len(name) > 55 {
		name = name[:55]
	}
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	conn, err := sql.Open("pgx", dsn+sep+"dbname="+name)
	must(err)
	t.Cleanup(func() { _ = conn.Close() })
	_, err = conn.ExecContext(ctx, `INSERT INTO public.exploration_deliveries(exploration_id,revision,goal_id,fact_id,name,digest,content) VALUES ($1,1,$2,$3,'snapshot_report.md',$4,$5)`, exp.ID, goal, fact, hex.EncodeToString(sum[:]), body)
	must(err)

	post := func(payload map[string]any, want int) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(payload)
		must(err)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/projects/%d/artifacts", p.Project), bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: aegissSessionCookie, Value: "test-session"})
		out := httptest.NewRecorder()
		h.ServeHTTP(out, req)
		if out.Code != want {
			t.Fatalf("publish want %d got %d %s", want, out.Code, out.Body.String())
		}
		return out
	}

	post(map[string]any{
		"source_task": exp.ID,
		"source_goal": goal,
		"source_fact": fact + 99,
		"name":        "snapshot_report.md",
	}, 404)

	rec := post(map[string]any{
		"source_task": exp.ID,
		"source_path": "snapshot_report.md",
		"source_goal": goal,
		"source_fact": fact,
		"name":        "snapshot_report.md",
		"summary":     "from delivery snapshot",
	}, 201)
	var saved db.DomainArtifact
	must(json.Unmarshal(rec.Body.Bytes(), &saved))
	if saved.Name != "snapshot_report.md" || saved.Path != "snapshot_report.md" {
		t.Fatalf("unexpected artifact %+v", saved)
	}
	_, got, err := s.ReadDomainArtifact(ctx, p.Project, 0, saved.ID, true)
	must(err)
	if !bytes.Equal(got, body) {
		t.Fatalf("published bytes %q", got)
	}
}
