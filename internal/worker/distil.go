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

// distilSchema is a distil run's answer (internal/prefs Result). Lists of
// objects with string fields only, like the watcher's.
const distilSchema = `{"type":"object","properties":{"summary":{"type":"string"},"candidates":{"type":"array","items":{"type":"object","properties":{"text":{"type":"string"},"scope":{"type":"string"},"kind":{"type":"string"},"evidence":{"type":"array","items":{"type":"string"}},"same_as":{"type":"string"},"conflicts_with":{"type":"string"}}}},"repeats":{"type":"array","items":{"type":"object","properties":{"preference_id":{"type":"string"},"evidence":{"type":"array","items":{"type":"string"}}}}},"corrections":{"type":"array","items":{"type":"string"}}},"required":["summary"]}`

// stageDistil: the agent reads one person's captured prompts and gate
// decisions in the workspace (distil_record) and proposes candidate
// preferences. No checkout, an empty folder, the review profile; the
// server checks and stores what it answers.
func (w *Worker) stageDistil(ctx context.Context, run *Run, log *slog.Logger) error {
	account := w.pickAccount(run, log)
	if account == nil {
		return w.noAccount(run, "distil")
	}
	dir := filepath.Join(w.cfg.StateDir, "runs", run.ID, "distil")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	prompt, err := renderPrompt("distil.md", map[string]any{"WorkspaceID": run.WorkspaceID})
	if err != nil {
		return err
	}
	log.Info("distilling", "account", account.Name)
	res := w.runAgent(ctx, w.agentRun(dir, prompt, distilSchema, nil, w.planTimeout(run.WorkspaceID), account, run, "review"))
	w.addUsage(run, res)
	if err := w.handleAgentOutcome(ctx, run, res, account, "distil"); err != nil {
		return err
	}
	var out struct {
		Summary string `json:"summary"`
	}
	if err := json.Unmarshal(res.Structured, &out); err != nil || strings.TrimSpace(out.Summary) == "" {
		return fmt.Errorf("the distil returned no usable result: %s", firstLine(res.Text))
	}
	return w.report(ctx, run, true, map[string]any{"summary": strings.TrimSpace(out.Summary), "watch": json.RawMessage(res.Structured)})
}
