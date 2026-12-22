package release

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"

	"go.pact.im/x/goship/internal/modsum"
	"go.pact.im/x/goship/internal/vcs"
	"go.pact.im/x/goship/internal/workspace"
)

// ExecuteOptions configures two-phase execution of a validated Plan across
// 1..N repositories.
type ExecuteOptions struct {
	Repos   []Repo
	Push    bool
	Remotes map[string]string
	OnStep  func(event StepEvent)
}

// StepKind identifies a lifecycle event emitted during Execute.
type StepKind string

// Supported lifecycle event kinds emitted during Execute.
const (
	StepCommit   StepKind = "commit"
	StepTag      StepKind = "tag"
	StepChecksum StepKind = "checksum"
	StepPublish  StepKind = "publish"
	StepPush     StepKind = "push"
)

// StepEvent reports progress during Execute.
type StepEvent struct {
	Kind    StepKind
	Repo    string
	Layer   int
	Module  string
	Tag     string
	Commit  string
	Message string
}

// RepoResult summarizes execution results for a single repository.
type RepoResult struct {
	Repo    string            `json:"repo,omitzero"`
	Publish vcs.PublishResult `json:"publish"`
	Commits []CommitRecord    `json:"commits,omitzero"`
	Pushed  bool              `json:"pushed"`
	Remote  string            `json:"remote,omitzero"`
	PushErr string            `json:"pushError,omitzero"`
}

// Result summarizes a completed release execution across all touched repositories.
type Result struct {
	Repos []RepoResult `json:"repos"`
}

// CommitRecord records a dependency-update commit created during a release.
type CommitRecord struct {
	Layer   int      `json:"layer"`
	ID      string   `json:"id"`
	Message string   `json:"message"`
	Files   []string `json:"files"`
}

// Execute runs plan.Ops inside isolated VCS sessions (one per touched
// repository), computing module checksums locally through sess.FS() and sharing
// them across repository boundaries. If any operation in Phase 1 fails, all
// sessions are closed with zero local mutations. Phase 2 publishes all sessions
// locally and optionally pushes repositories in plan.PushOrder.
func Execute(ctx context.Context, plan *Plan, opts ExecuteOptions) (_ *Result, retErr error) {
	repoByName := make(map[string]Repo, len(opts.Repos))
	for _, r := range opts.Repos {
		repoByName[r.Name] = r
	}
	revByName := make(map[string]vcs.Revision, len(plan.Repos))
	for _, ri := range plan.Repos {
		revByName[ri.Name] = ri.Revision
	}

	// Open isolated sessions for every repository touched by plan.Ops.
	sessions := make(map[string]vcs.Session, len(plan.PushOrder))
	defer func() {
		for _, repoName := range plan.PushOrder {
			if sess, ok := sessions[repoName]; ok {
				retErr = errors.Join(retErr, sess.Close())
			}
		}
	}()
	for _, repoName := range plan.PushOrder {
		r, ok := repoByName[repoName]
		if !ok {
			return nil, &MissingRepoBackendError{Repo: repoName}
		}
		sess, err := r.VCS.Begin(ctx, revByName[repoName])
		if err != nil {
			return nil, fmt.Errorf("begin session for %s: %w", repoLabel(repoName), err)
		}
		sessions[repoName] = sess
	}

	emit := func(ev StepEvent) {
		if opts.OnStep != nil {
			opts.OnStep(ev)
		}
	}

	// Phase 1: execute all plan.Ops in isolated sessions, sharing checksums across repos.
	checksums := make(map[string]modsum.Checksums, plan.TotalModules)
	commitsByRepo := make(map[string][]CommitRecord, len(sessions))
	trackedCache := make(map[string][]vcs.FileEntry, len(sessions))

	for _, op := range plan.Ops {
		repoName := op.Repo()
		sess := sessions[repoName]
		switch op.Type {
		case OpCommit:
			c := op.Commit
			rec, err := commitUpdates(ctx, sess, c.Layer, c.Message, c.Updates, checksums)
			if err != nil {
				return nil, err
			}
			if rec != nil {
				commitsByRepo[repoName] = append(commitsByRepo[repoName], *rec)
				delete(trackedCache, repoName)
				emit(StepEvent{
					Kind:    StepCommit,
					Repo:    repoName,
					Layer:   c.Layer,
					Commit:  rec.ID,
					Message: rec.Message,
				})
			}

		case OpTag:
			t := op.Tag
			mod := t.Module
			if err := sess.Tag(ctx, mod.Tag, vcs.TagOptions{Message: mod.TagMessage}); err != nil {
				return nil, fmt.Errorf("tag %s in %s: %w", mod.Tag, repoLabel(repoName), err)
			}
			emit(StepEvent{
				Kind:   StepTag,
				Repo:   repoName,
				Layer:  t.Layer,
				Module: mod.Path,
				Tag:    mod.Tag,
			})

			if t.NeedChecksum {
				tracked, ok := trackedCache[repoName]
				if !ok {
					var err error
					tracked, err = sess.ListFiles(ctx, "")
					if err != nil {
						return nil, fmt.Errorf("list tracked files for %s: %w", repoLabel(repoName), err)
					}
					trackedCache[repoName] = tracked
				}
				cs, err := modsum.ComputeFS(sess.FS(), mod.Dir, mod.Path, mod.TargetVersion, tracked)
				if err != nil {
					return nil, fmt.Errorf("compute checksums for %s@%s: %w", mod.Path, mod.TargetVersion, err)
				}
				checksums[mod.Path] = cs
				emit(StepEvent{
					Kind:   StepChecksum,
					Repo:   repoName,
					Layer:  t.Layer,
					Module: mod.Path,
					Tag:    mod.Tag,
				})
			}
		}
	}

	// Phase 2: publish all sessions locally, then push in topological PushOrder.
	repoResults := make([]RepoResult, 0, len(plan.PushOrder))
	var pushFailures []RepoPushFailure

	for _, repoName := range plan.PushOrder {
		r := repoByName[repoName]
		sess := sessions[repoName]
		remote := resolveRemote(r, opts.Remotes)

		pub, err := sess.Publish(ctx)
		if err != nil {
			return nil, fmt.Errorf("publish %s: %w", repoLabel(repoName), err)
		}
		pub.PushHint = r.VCS.PushHint(remote, pub)
		emit(StepEvent{
			Kind:    StepPublish,
			Repo:    repoName,
			Commit:  pub.FinalID,
			Message: fmt.Sprintf("published %d tags", len(pub.Tags)),
		})

		rr := RepoResult{
			Repo:    repoName,
			Publish: pub,
			Commits: commitsByRepo[repoName],
			Remote:  remote,
		}
		if opts.Push {
			if err := r.VCS.Push(ctx, remote, pub.Ref, pub.Tags); err != nil {
				rr.PushErr = err.Error()
				pushFailures = append(pushFailures, RepoPushFailure{
					Repo:     repoName,
					PushHint: pub.PushHint,
					Err:      err,
				})
			} else {
				rr.Pushed = true
				emit(StepEvent{
					Kind:    StepPush,
					Repo:    repoName,
					Message: "pushed to remote",
				})
			}
		}
		repoResults = append(repoResults, rr)
	}

	res := &Result{Repos: repoResults}
	if len(pushFailures) > 0 {
		return res, &PushError{Failures: pushFailures}
	}
	return res, nil
}

func resolveRemote(r Repo, overrides map[string]string) string {
	if rem, ok := overrides[r.Name]; ok {
		return rem
	}
	if rem, ok := overrides[""]; ok {
		return rem
	}
	return r.Remote
}

func commitUpdates(
	ctx context.Context,
	sess vcs.Session,
	layer int,
	message string,
	updates []DepUpdate,
	checksums map[string]modsum.Checksums,
) (*CommitRecord, error) {
	sessFS := sess.FS()
	var changedFiles []string

	for _, u := range updates {
		if len(u.Deps) == 0 && len(u.TransitiveDeps) == 0 {
			continue
		}
		depUpdates := make(map[string]modsum.Checksums, len(u.Deps))
		for _, depPath := range u.Deps {
			if cs, ok := checksums[depPath]; ok {
				depUpdates[depPath] = cs
			}
		}
		var transitiveUpdates map[string]modsum.Checksums
		for _, depPath := range u.TransitiveDeps {
			if cs, ok := checksums[depPath]; ok {
				if transitiveUpdates == nil {
					transitiveUpdates = make(map[string]modsum.Checksums, len(u.TransitiveDeps))
				}
				transitiveUpdates[depPath] = cs
			}
		}
		if len(depUpdates) == 0 && len(transitiveUpdates) == 0 {
			continue
		}

		goModPath := joinModulePath(u.Dir, workspace.GoModFile)
		goSumPath := joinModulePath(u.Dir, workspace.GoSumFile)

		modBytes, err := fs.ReadFile(sessFS, goModPath)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", goModPath, err)
		}
		sumBytes, err := fs.ReadFile(sessFS, goSumPath)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("read %s: %w", goSumPath, err)
		}

		rewritten, err := modsum.RewriteModule(goModPath, modBytes, sumBytes, depUpdates, transitiveUpdates)
		if err != nil {
			return nil, fmt.Errorf("rewrite %s: %w", goModPath, err)
		}
		if rewritten.ModChanged {
			if err := sess.WriteFile(goModPath, rewritten.GoMod); err != nil {
				return nil, fmt.Errorf("write %s: %w", goModPath, err)
			}
			changedFiles = append(changedFiles, goModPath)
		}
		if rewritten.SumChanged {
			if err := sess.WriteFile(goSumPath, rewritten.GoSum); err != nil {
				return nil, fmt.Errorf("write %s: %w", goSumPath, err)
			}
			changedFiles = append(changedFiles, goSumPath)
		}
	}

	if len(changedFiles) == 0 {
		return nil, nil
	}
	slices.Sort(changedFiles)

	commitID, err := sess.Commit(ctx, changedFiles, vcs.CommitOptions{Message: message})
	if err != nil {
		return nil, fmt.Errorf("commit layer %d updates: %w", layer, err)
	}
	return &CommitRecord{
		Layer:   layer,
		ID:      commitID,
		Message: message,
		Files:   changedFiles,
	}, nil
}

func joinModulePath(modDir, file string) string {
	dir := cmp.Or(path.Clean(modDir), ".")
	if dir == "." {
		return file
	}
	return path.Join(dir, file)
}
