package worker

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Outcome checks: the server hands an idle worker the look-ups of signed-off
// items' pull requests in the workspaces it can reach on the forge (POST
// /api/workers/{id}/outcome-checks), whichever worker implemented them. The
// worker looks each one up with the workspace's push token and says what it
// found; the server records the outcome or schedules the next look-up.
// Nothing here depends on the worker's own files.

const (
	// outcomeClaimEvery spaces the worker's asks for checks.
	outcomeClaimEvery = 10 * time.Minute
	// outcomeClaimBudget bounds one round of look-ups.
	outcomeClaimBudget = time.Minute
	// outcomeServerOld: how long to wait before asking again a server
	// that does not hand out outcome checks.
	outcomeServerOld = 6 * time.Hour
)

// OutcomeCheckJob is one look-up the server handed out.
type OutcomeCheckJob struct {
	ItemID      string `json:"item_id"`
	WorkspaceID string `json:"workspace_id"`
	PRURL       string `json:"pr_url"`
	SignedHead  string `json:"signed_head"`
	Final       bool   `json:"final"`
}

// OutcomeCheckResult is what the worker found (the server's
// inbox.OutcomeCheckResult).
type OutcomeCheckResult struct {
	State    string     `json:"state,omitempty"`
	MergeSHA string     `json:"merge_sha,omitempty"`
	HeadSHA  string     `json:"head_sha,omitempty"`
	MergedAt *time.Time `json:"merged_at,omitempty"`
	ClosedAt *time.Time `json:"closed_at,omitempty"`
	Error    string     `json:"error,omitempty"`
}

// ClaimOutcomeChecks asks for due look-ups in the workspaces named.
func (c *Client) ClaimOutcomeChecks(ctx context.Context, workerID string, workspaces []string) ([]OutcomeCheckJob, error) {
	var out struct {
		Checks []OutcomeCheckJob `json:"checks"`
	}
	err := c.do(ctx, "POST", "/api/workers/"+url.PathEscape(workerID)+"/outcome-checks", map[string]any{"workspaces": workspaces}, &out)
	return out.Checks, err
}

// ReportOutcomeCheck says what the worker found for one look-up.
func (c *Client) ReportOutcomeCheck(ctx context.Context, workerID, itemID string, res OutcomeCheckResult) error {
	return c.do(ctx, "POST", "/api/workers/"+url.PathEscape(workerID)+"/outcome-checks/"+url.PathEscape(itemID), res, nil)
}

// maybeCheckOutcomes runs while idle: at most every outcomeClaimEvery, it
// asks for due look-ups in the workspaces whose pull requests it can reach
// and answers each one.
func (w *Worker) maybeCheckOutcomes(ctx context.Context) {
	now := time.Now()
	if now.Before(w.nextOutcomeClaim) {
		return
	}
	w.nextOutcomeClaim = now.Add(outcomeClaimEvery)
	clients := w.outcomeClients()
	if len(clients) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, outcomeClaimBudget)
	defer cancel()
	workspaces := make([]string, 0, len(clients))
	for ws := range clients {
		workspaces = append(workspaces, ws)
	}
	jobs, err := w.client.ClaimOutcomeChecks(ctx, w.cfg.ID, workspaces)
	if err != nil {
		if serverLacks(err) {
			w.nextOutcomeClaim = now.Add(outcomeServerOld)
			return
		}
		if strings.Contains(err.Error(), ": 403 ") {
			// The key is not a worker key: ask again only hours later.
			w.nextOutcomeClaim = now.Add(outcomeServerOld)
			w.log.Warn("the server hands outcome checks only to worker keys; this worker's key is not one (skopos key edit <id> --worker)")
			return
		}
		w.log.Warn("asking for outcome checks failed", "err", err)
		return
	}
	for _, job := range jobs {
		if ctx.Err() != nil {
			return // the lease runs out and the check goes to the next worker
		}
		c := clients[job.WorkspaceID]
		if c == nil {
			continue
		}
		res := lookUpOutcome(ctx, c, job)
		if err := w.client.ReportOutcomeCheck(ctx, w.cfg.ID, job.ItemID, res); err != nil {
			w.log.Warn("reporting an outcome check failed", "item", job.ItemID, "err", err)
			continue
		}
		if res.Error != "" {
			w.log.Info("could not look up the pull request", "item", job.ItemID, "pr", job.PRURL, "reason", res.Error)
		} else if res.State != "open" || job.Final {
			w.log.Info("reported what became of the branch", "item", job.ItemID, "pr", job.PRURL, "state", res.State)
		}
	}
}

// serverLacks: the server answers that it has no such endpoint (a release
// from before outcome checks).
func serverLacks(err error) bool {
	s := err.Error()
	return strings.Contains(s, ": 404 ") || strings.Contains(s, ": 405 ")
}

// outcomeClients: a pull-request client per workspace whose repo can look
// up its pull requests (a push block with a forge kind and a token that is
// set).
func (w *Worker) outcomeClients() map[string]*prClient {
	out := map[string]*prClient{}
	for _, ws := range w.cfg.Workspaces {
		repo := w.repo(ws)
		if repo == nil || repo.Push.TokenEnv == "" {
			continue
		}
		token := os.Getenv(repo.Push.TokenEnv)
		if token == "" {
			continue
		}
		c, err := newPRClient(repo.Push.Kind, repo.Push.RemoteURL, token)
		if err != nil {
			continue
		}
		out[ws] = c
	}
	return out
}

// lookUpOutcome reads one pull request. A pull request on another
// repository than the workspace's push remote is never looked up with its
// token: the address is answered as an error.
func lookUpOutcome(ctx context.Context, c *prClient, job OutcomeCheckJob) OutcomeCheckResult {
	number, err := c.numberOf(job.PRURL)
	if err != nil {
		return OutcomeCheckResult{Error: err.Error()}
	}
	pr, err := c.Get(ctx, number)
	if err != nil {
		var pe *prError
		if errors.As(err, &pe) {
			return OutcomeCheckResult{Error: fmt.Sprintf("the forge answered %d", pe.Status)}
		}
		return OutcomeCheckResult{Error: firstLine(err.Error())}
	}
	rep, _ := outcomeOf(pr, true)
	return OutcomeCheckResult{State: rep.State, MergeSHA: rep.MergeSHA, HeadSHA: pr.Head.SHA, MergedAt: rep.MergedAt, ClosedAt: rep.ClosedAt}
}

// numberOf reads a pull request's number from its address, which must be
// on this client's repository: the forge's host, owner and repository,
// then pull/<n> (GitHub) or pulls/<n> (Gitea).
func (c *prClient) numberOf(prURL string) (int, error) {
	u, err := url.Parse(strings.TrimSpace(prURL))
	if err != nil || u.Host == "" {
		return 0, fmt.Errorf("the pull request address %q is not a URL", prURL)
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 4 {
		return 0, fmt.Errorf("the pull request address %q does not name a pull request", prURL)
	}
	tail := parts[len(parts)-4:]
	// The token only ever goes to this client's own owner/repository; the
	// address must name the same one, so the number is that repository's.
	if (c.host != "" && !strings.EqualFold(u.Host, c.host)) || !strings.EqualFold(tail[0], c.owner) || !strings.EqualFold(strings.TrimSuffix(tail[1], ".git"), c.repo) ||
		(tail[2] != "pull" && tail[2] != "pulls") {
		return 0, fmt.Errorf("the pull request %s is not on this worker's push remote (%s/%s/%s)", prURL, c.host, c.owner, c.repo)
	}
	n, err := strconv.Atoi(tail[3])
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("the pull request address %q has no number", prURL)
	}
	return n, nil
}
