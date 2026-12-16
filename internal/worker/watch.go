package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

// watchSchema is the watcher's answer (internal/watch Result). Lists of
// objects with string fields only: a runner without native structured
// output has its output checked against it. A proposal's value is a JSON
// document written as a string for the same reason; the server reads it.
const watchSchema = `{"type":"object","properties":{"summary":{"type":"string"},"observations":{"type":"array","items":{"type":"object","properties":{"kind":{"type":"string"},"text":{"type":"string"},"evidence":{"type":"array","items":{"type":"string"}}}}},"proposals":{"type":"array","items":{"type":"object","properties":{"target":{"type":"string"},"name":{"type":"string"},"change":{"type":"string"},"why":{"type":"string"},"evidence":{"type":"array","items":{"type":"string"}},"same_as":{"type":"string"},"value":{"type":"string"}}}}},"required":["summary"]}`

// watchResult is what the agent answers; the server checks and stores it.
type watchResult struct {
	Summary      string          `json:"summary"`
	Observations json.RawMessage `json:"observations,omitempty"`
	Proposals    json.RawMessage `json:"proposals,omitempty"`
}

// stageWatch: the watcher reads a closed item's record through its tools
// and reports observations and proposals. No checkout and no setup: the
// agent works in an empty folder of the run, and reads code through the
// index tools only. It runs with the review profile (stagePhase).
func (w *Worker) stageWatch(ctx context.Context, run *Run, log *slog.Logger) error {
	account := w.pickAccount(run, log)
	if account == nil {
		return w.noAccount(run, "watch")
	}
	item, err := w.client.GetItem(ctx, run.ItemID)
	if err != nil {
		return err
	}
	dir := filepath.Join(w.cfg.StateDir, "runs", run.ID, "watch")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	// A weekly watch's item is the period's, done from the start: it reads
	// the period's items instead of one.
	file := "watch.md"
	if item.Kind == "period" {
		file = "watch_period.md"
	}
	prompt, err := renderPrompt(file, map[string]any{"ItemID": run.ItemID, "Title": item.Title, "Status": item.Status})
	if err != nil {
		return err
	}
	log.Info("watching", "account", account.Name, "item", run.ItemID)
	res := w.runAgent(ctx, w.agentRun(dir, prompt, watchSchema, nil, w.planTimeout(run.WorkspaceID), account, run, "review"))
	w.addUsage(run, res)
	if err := w.handleAgentOutcome(ctx, run, res, account, "watch"); err != nil {
		return err
	}
	var wr watchResult
	if err := json.Unmarshal(res.Structured, &wr); err != nil || strings.TrimSpace(wr.Summary) == "" {
		return fmt.Errorf("the watch returned no usable result: %s", firstLine(res.Text))
	}
	return w.report(ctx, run, true, map[string]any{"summary": strings.TrimSpace(wr.Summary), "watch": json.RawMessage(res.Structured)})
}
