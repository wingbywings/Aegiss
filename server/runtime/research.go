package runtimeapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/wingbywings/Aegiss/internal/evaluation"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/research"
	"github.com/wingbywings/Aegiss/internal/taskplan"
)

func (a *aegissAPI) marketResearch(w http.ResponseWriter, r *http.Request) {
	project, ok := aegissID(w, r, "project")
	if !ok {
		return
	}
	key, ok := aegissRequestKey(w, r)
	if !ok {
		return
	}
	var req struct {
		Snapshot int64             `json:"snapshot_id,string"`
		Outcome  int64             `json:"settlement_id,string,omitempty"`
		Forecast int64             `json:"forecast_run_id,string,omitempty"`
		Review   evaluation.Policy `json:"evaluation,omitempty"`
	}
	if !aegissDecode(w, r, &req) {
		return
	}
	if req.Snapshot <= 0 || req.Outcome < 0 || req.Forecast < 0 || (req.Outcome == 0) != (req.Forecast == 0) {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_research_request")
		return
	}
	ctx := r.Context()
	input, path, err := a.store.GetProjectUpload(ctx, project, req.Snapshot)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	frozen, err := execution.ReadProjectUpload(a.dataDir, project, path, input, 2<<20)
	if err != nil {
		aegissError(w, http.StatusConflict, "market_snapshot_integrity")
		return
	}
	report, err := research.Forecast(ctx, frozen)
	if err != nil {
		aegissError(w, http.StatusUnprocessableEntity, "invalid_market_snapshot")
		return
	}
	snapshotID := strconv.FormatInt(req.Snapshot, 10)
	def := taskplan.Definition{Goal: "Forecast report · " + report.SnapshotVersion, Inputs: []string{snapshotID}, Outputs: []string{"forecast.json"},
		Steps:      []taskplan.Step{{Key: "forecast", Operation: "market_report", Inputs: []string{"input:" + snapshotID}, Outputs: []string{"forecast.json"}}},
		Evaluation: req.Review}
	if req.Outcome != 0 {
		parent, err := a.store.GetProjectRun(ctx, project, req.Forecast)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		origin, err := a.store.RunDefinition(ctx, parent)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		if parent.State != "completed" || len(origin.Steps) != 1 || origin.Steps[0].Operation != "market_report" ||
			len(origin.Inputs) != 1 || origin.Inputs[0] != snapshotID {
			aegissError(w, http.StatusConflict, "unverified_forecast")
			return
		}
		artifact, err := a.store.GetRunArtifact(ctx, project, parent.ID, "forecast.json")
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		original, err := execution.ReadArtifact(a.dataDir, project, parent.ID, artifact)
		canonical, encodeErr := research.ReportBytes(report)
		if err != nil || encodeErr != nil || !bytes.Equal(original, canonical) {
			aegissError(w, http.StatusConflict, "forecast_integrity")
			return
		}
		data, location, err := a.store.GetProjectUpload(ctx, project, req.Outcome)
		if err != nil {
			aegissStoreError(w, err)
			return
		}
		outcomes, err := execution.ReadProjectUpload(a.dataDir, project, location, data, 2<<20)
		if err != nil {
			aegissError(w, http.StatusConflict, "settlement_integrity")
			return
		}
		if _, err := research.ReplaySettlement(ctx, frozen, outcomes); err != nil {
			aegissError(w, http.StatusUnprocessableEntity, "invalid_settlement")
			return
		}
		outcomeID := strconv.FormatInt(req.Outcome, 10)
		def.Goal = "Settlement follow-up · " + report.SnapshotVersion
		def.Inputs = append(def.Inputs, outcomeID)
		def.Outputs = []string{"settlement.json"}
		def.Steps = []taskplan.Step{{Key: "settlement", Operation: "market_settlement", Inputs: []string{"input:" + snapshotID, "input:" + outcomeID}, Outputs: def.Outputs}}
		def.Research = &taskplan.ResearchSource{ForecastRun: parent.ID, ForecastSHA: artifact.SHA256}
	}
	raw, err := json.Marshal(def)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	run, err := a.store.StartAutoTask(ctx, project, raw, "market:"+key)
	if err != nil {
		aegissStoreError(w, err)
		return
	}
	aegissResource(w, http.StatusCreated, int(run.Revision), run)
}
