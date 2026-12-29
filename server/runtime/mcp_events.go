package runtimeapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/mcprpc"
)

func emitEventToolSchema(ext db.DomainExtension) map[string]any {
	return map[string]any{
		"name": "emit_event",
		"description": fmt.Sprintf(
			"Deliver one untrusted event for bound topic %q. project_id and extension_id are fixed by your token and cannot be overridden. payload must be a JSON object up to 16 KiB. Pass fixed RFC 3339 observed_at and expires_at if you need idempotent retry replay; otherwise the server fills current time and a 5-minute expiry.",
			ext.Topic,
		),
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"event_id": map[string]any{
					"type":      "string",
					"minLength": 1,
					"maxLength": 160,
				},
				"payload": map[string]any{
					"type": "object",
				},
				"topic": map[string]any{
					"type": "string",
					"enum": []string{ext.Topic},
				},
				"observed_at": map[string]any{
					"type":   "string",
					"format": "date-time",
				},
				"expires_at": map[string]any{
					"type":   "string",
					"format": "date-time",
				},
			},
			"required":             []string{"event_id", "payload"},
			"additionalProperties": false,
		},
	}
}

func (a *aegissAPI) mcpRunExtensionTool(w http.ResponseWriter, r *http.Request, req mcprpc.Request, caller mcpCallerAuth) {
	if caller.extension == nil {
		mcprpc.WriteError(w, http.StatusOK, req.ID, mcprpc.InvalidParams, "unknown or unauthorized tool")
		return
	}
	var call struct {
		Name      string `json:"name"`
		Arguments struct {
			EventID    string          `json:"event_id"`
			Topic      string          `json:"topic,omitempty"`
			ObservedAt string          `json:"observed_at,omitempty"`
			ExpiresAt  string          `json:"expires_at,omitempty"`
			Payload    json.RawMessage `json:"payload"`
		} `json:"arguments"`
	}
	decoder := json.NewDecoder(bytes.NewReader(req.Params))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&call); err != nil {
		mcprpc.WriteError(w, http.StatusOK, req.ID, mcprpc.InvalidParams, "invalid tool parameters")
		return
	}
	if call.Name != "emit_event" {
		mcprpc.WriteError(w, http.StatusOK, req.ID, mcprpc.InvalidParams, "unknown or unauthorized tool")
		return
	}
	now := time.Now().UTC()
	topic := call.Arguments.Topic
	if topic == "" {
		topic = caller.extension.Topic
	}
	observed := now
	if call.Arguments.ObservedAt != "" {
		parsed, err := time.Parse(time.RFC3339Nano, call.Arguments.ObservedAt)
		if err != nil {
			mcprpc.WriteError(w, http.StatusOK, req.ID, mcprpc.InvalidParams, "invalid observed_at timestamp")
			return
		}
		observed = parsed
	}
	expires := observed.Add(5 * time.Minute)
	if call.Arguments.ExpiresAt != "" {
		parsed, err := time.Parse(time.RFC3339Nano, call.Arguments.ExpiresAt)
		if err != nil {
			mcprpc.WriteError(w, http.StatusOK, req.ID, mcprpc.InvalidParams, "invalid expires_at timestamp")
			return
		}
		expires = parsed
	}
	envelope := db.ExtensionEnvelope{
		EventID:    call.Arguments.EventID,
		Topic:      topic,
		Schema:     1,
		ObservedAt: observed,
		ExpiresAt:  expires,
		Payload:    call.Arguments.Payload,
	}
	receipt, err := a.store.ReceiveExtensionEvent(r.Context(), caller.extension.ID, caller.extensionToken, envelope, now)
	if err != nil {
		var errObj map[string]any
		switch {
		case errors.Is(err, db.ErrExtensionToken):
			a.tokenFailLimiter.RecordFailure(clientIP(r, a.trustProxy))
			errObj = map[string]any{"code": "extension_token_required"}
		case errors.Is(err, db.ErrExtensionEnvelope):
			errObj = map[string]any{"code": "invalid_extension_request"}
		case errors.Is(err, db.ErrExtensionRate):
			errObj = map[string]any{"code": "rate_limited", "retry_after_seconds": 60}
		case errors.Is(err, db.ErrAegissConflict):
			errObj = map[string]any{"code": "extension_conflict"}
		default:
			errObj = map[string]any{"code": "extension_unavailable"}
		}
		errJSON, _ := json.Marshal(errObj)
		mcprpc.WriteResult(w, req.ID, map[string]any{
			"isError":           true,
			"structuredContent": errObj,
			"content":           []map[string]string{{"type": "text", "text": string(errJSON)}},
		})
		return
	}
	if !receipt.Replay && a.live != nil {
		select {
		case a.live.extensionWake <- struct{}{}:
		default:
		}
	}
	status := "accepted"
	if receipt.Replay {
		status = "replay"
	}
	data := map[string]any{
		"id":     receipt.ID,
		"replay": receipt.Replay,
		"status": status,
		"topic":  topic,
	}
	dataJSON, _ := json.Marshal(data)
	mcprpc.WriteResult(w, req.ID, map[string]any{
		"isError":           false,
		"structuredContent": data,
		"content":           []map[string]string{{"type": "text", "text": string(dataJSON)}},
	})
}
