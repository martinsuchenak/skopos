package worker

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/martinsuchenak/skopos/internal/repoprobe"
)

// Setup probes: the server asks an idle worker to read the repository of a
// workspace that is not set up yet (POST /api/workers/{id}/setup-probes),
// and proposes the workspace's config from what it reports. The worker
// reads origin's default branch through git — the files a clone holds, no
// checkout, nothing run — and only in a clone it already has: it never
// clones a workspace for this.

const (
	// setupProbeEvery spaces the worker's asks for probes.
	setupProbeEvery = 15 * time.Minute
	// setupProbeBudget bounds one round of probes.
	setupProbeBudget = 2 * time.Minute
	// setupProbeServerOld: how long to wait before asking again a server
	// that does not hand out probes, or refuses this worker's key.
	setupProbeServerOld = 6 * time.Hour
	// setupProbeFileMax: a file larger than this is read as empty.
	setupProbeFileMax = 1 << 20
)

// SetupProbeJob is one probe the server handed out.
type SetupProbeJob struct {
	WorkspaceID string `json:"workspace_id"`
}

// ClaimSetupProbes asks for the probes of the workspaces named.
func (c *Client) ClaimSetupProbes(ctx context.Context, workerID string, workspaces []string) ([]SetupProbeJob, error) {
	var out struct {
		Probes []SetupProbeJob `json:"probes"`
	}
	err := c.do(ctx, "POST", "/api/workers/"+url.PathEscape(workerID)+"/setup-probes", map[string]any{"workspaces": workspaces}, &out)
	return out.Probes, err
}

// ReportSetupProbe sends a probe's result, or why it failed.
func (c *Client) ReportSetupProbe(ctx context.Context, workerID, ws string, probe *repoprobe.Proposal, errText string) error {
	body := map[string]any{"probe": probe, "error": errText}
	return c.do(ctx, "POST", "/api/workers/"+url.PathEscape(workerID)+"/setup-probes/"+url.PathEscape(ws), body, nil)
}

// maybeProbeSetups runs while idle: at most every setupProbeEvery, it asks
// for the probes of the workspaces it has a clone of and answers each one.
func (w *Worker) maybeProbeSetups(ctx context.Context) {
	now := time.Now()
	if now.Before(w.nextSetupProbe) {
		return
	}
	w.nextSetupProbe = now.Add(setupProbeEvery)
	var workspaces []string
	for _, ws := range w.cfg.Workspaces {
		if repo := w.repo(ws); repo != nil && repo.Path != "" && isGitClone(repo.Path) {
			workspaces = append(workspaces, ws)
		}
	}
	if len(workspaces) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, setupProbeBudget)
	defer cancel()
	jobs, err := w.client.ClaimSetupProbes(ctx, w.cfg.ID, workspaces)
	if err != nil {
		if serverLacks(err) || strings.Contains(err.Error(), ": 403 ") {
			w.nextSetupProbe = now.Add(setupProbeServerOld)
			return
		}
		w.log.Warn("asking for setup probes failed", "err", err)
		return
	}
	for _, job := range jobs {
		if ctx.Err() != nil {
			return // the lease runs out and the probe goes to the next worker
		}
		repo := w.repo(job.WorkspaceID)
		if repo == nil {
			continue
		}
		probe, perr := w.probeSetup(ctx, repo, job.WorkspaceID)
		errText := ""
		if perr != nil {
			errText = w.redactor().Replace(perr.Error())
			probe = nil
		}
		if err := w.client.ReportSetupProbe(ctx, w.cfg.ID, job.WorkspaceID, probe, errText); err != nil {
			w.log.Warn("reporting a setup probe failed", "workspace", job.WorkspaceID, "err", err)
			continue
		}
		if perr != nil {
			w.log.Info("could not read the repository for its setup", "workspace", job.WorkspaceID, "reason", errText)
		} else {
			w.log.Info("read the repository for its setup", "workspace", job.WorkspaceID)
		}
	}
}

// probeSetup reads origin's default branch of the clone (fetched first,
// under the clone's lock) and proposes the workspace's config from it.
func (w *Worker) probeSetup(ctx context.Context, repo *Repo, ws string) (*repoprobe.Proposal, error) {
	sha, err := w.withCloneLock(ctx, repo, func() (string, error) { return fetchBranch(ctx, repo.Path, repo.DefaultBranch) })
	if err != nil {
		return nil, err
	}
	list, err := git(ctx, repo.Path, "ls-tree", "-r", "-z", "--name-only", sha)
	if err != nil {
		return nil, err
	}
	var tracked []string
	for _, f := range strings.Split(list, "\x00") {
		if f != "" {
			tracked = append(tracked, f)
		}
	}
	return repoprobe.ProposeTracked(&commitFS{ctx: ctx, dir: repo.Path, sha: sha}, tracked, ws)
}

// commitFS reads files of one commit through git (no checkout): only Open
// of a file, which is what the probe uses with a tracked list.
type commitFS struct {
	ctx context.Context
	dir string
	sha string
}

func (c *commitFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) || name == "." {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	size, err := git(c.ctx, c.dir, "cat-file", "-s", c.sha+":"+name)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	if n, err := strconv.ParseInt(size, 10, 64); err != nil || n > setupProbeFileMax {
		return &commitFile{name: name}, nil
	}
	cmd, err := gitCommand(c.ctx, c.dir, nil, "cat-file", "blob", c.sha+":"+name)
	if err != nil {
		return nil, err
	}
	out, err := cmd.Output()
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: errors.Join(fs.ErrNotExist, err)}
	}
	return &commitFile{name: name, r: bytes.NewReader(out), size: int64(len(out))}, nil
}

type commitFile struct {
	name string
	r    *bytes.Reader
	size int64
}

func (f *commitFile) Read(p []byte) (int, error) {
	if f.r == nil {
		return 0, io.EOF
	}
	return f.r.Read(p)
}
func (f *commitFile) Close() error               { return nil }
func (f *commitFile) Stat() (fs.FileInfo, error) { return commitInfo{f}, nil }

type commitInfo struct{ f *commitFile }

func (i commitInfo) Name() string       { return i.f.name[strings.LastIndex(i.f.name, "/")+1:] }
func (i commitInfo) Size() int64        { return i.f.size }
func (i commitInfo) Mode() fs.FileMode  { return 0o444 }
func (i commitInfo) ModTime() time.Time { return time.Time{} }
func (i commitInfo) IsDir() bool        { return false }
func (i commitInfo) Sys() any           { return nil }
