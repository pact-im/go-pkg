package release

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"

	"go.pact.im/x/goship/internal/modsum"
	"go.pact.im/x/goship/internal/vcs"
)

// ExecuteOptions configures execution of a validated Plan.
type ExecuteOptions struct {
	VCS    vcs.VCS
	Push   bool
	Remote string
	OnStep func(event StepEvent)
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
	Layer   int
	Module  string
	Tag     string
	Commit  string
	Message string
}

// Result summarizes a completed release execution.
type Result struct {
	Publish vcs.PublishResult `json:"publish"`
	Commits []CommitRecord    `json:"commits,omitzero"`
	Pushed  bool              `json:"pushed"`
	Remote  string            `json:"remote,omitzero"`
}

// CommitRecord records a dependency-update commit created during a release.
type CommitRecord struct {
	Layer   int      `json:"layer"`
	ID      string   `json:"id"`
	Message string   `json:"message"`
	Files   []string `json:"files"`
}

// Execute runs plan inside an isolated VCS session, computing module checksums
// locally through sess.FS() and publishing commits and tags atomically at the
// end. Execute performs no direct os/filepath I/O.
func Execute(ctx context.Context, plan *Plan, opts ExecuteOptions) (*Result, error) {
	sess, err := opts.VCS.Begin(ctx, plan.Revision)
	if err != nil {
		return nil, err
	}
	defer func() {
		_ = sess.Close()
	}()

	emit := func(ev StepEvent) {
		if opts.OnStep != nil {
			opts.OnStep(ev)
		}
	}

	checksums := make(map[string]modsum.Checksums, plan.TotalModules)
	var commits []CommitRecord

	for idx, layer := range plan.Layers {
		if len(checksums) > 0 && layer.CommitMessage != "" {
			rec, err := commitLayerUpdates(ctx, sess, layer, checksums)
			if err != nil {
				return nil, err
			}
			if rec != nil {
				commits = append(commits, *rec)
				emit(StepEvent{
					Kind:    StepCommit,
					Layer:   layer.Index,
					Commit:  rec.ID,
					Message: rec.Message,
				})
			}
		}

		var tracked []vcs.FileEntry
		needChecksums := idx < len(plan.Layers)-1 || len(plan.PostUpdates) > 0
		if needChecksums {
			tracked, err = sess.ListFiles(ctx, "")
			if err != nil {
				return nil, fmt.Errorf("list tracked files for layer %d: %w", layer.Index, err)
			}
		}

		sessFS := sess.FS()
		for _, mod := range layer.Modules {
			if err := sess.Tag(ctx, mod.Tag, vcs.TagOptions{Message: mod.TagMessage}); err != nil {
				return nil, fmt.Errorf("tag %s: %w", mod.Tag, err)
			}
			emit(StepEvent{
				Kind:   StepTag,
				Layer:  layer.Index,
				Module: mod.Path,
				Tag:    mod.Tag,
			})

			if needChecksums {
				cs, err := modsum.ComputeFS(sessFS, mod.Dir, mod.Path, mod.TargetVersion, tracked)
				if err != nil {
					return nil, fmt.Errorf("compute checksums for %s@%s: %w", mod.Path, mod.TargetVersion, err)
				}
				checksums[mod.Path] = cs
				emit(StepEvent{
					Kind:   StepChecksum,
					Layer:  layer.Index,
					Module: mod.Path,
					Tag:    mod.Tag,
				})
			}
		}
	}

	if len(plan.PostUpdates) > 0 && len(checksums) > 0 && plan.PostCommitMessage != "" {
		postLayer := LayerPlan{
			Index:         len(plan.Layers),
			CommitMessage: plan.PostCommitMessage,
			Modules:       make([]ModulePlan, len(plan.PostUpdates)),
		}
		for i, cu := range plan.PostUpdates {
			postLayer.Modules[i] = ModulePlan{
				Path: cu.Path,
				Dir:  cu.Dir,
				Deps: cu.Deps,
			}
		}
		rec, err := commitLayerUpdates(ctx, sess, postLayer, checksums)
		if err != nil {
			return nil, err
		}
		if rec != nil {
			commits = append(commits, *rec)
			emit(StepEvent{
				Kind:    StepCommit,
				Layer:   postLayer.Index,
				Commit:  rec.ID,
				Message: rec.Message,
			})
		}
	}

	pub, err := sess.Publish(ctx)
	if err != nil {
		return nil, err
	}
	pub.PushHint = opts.VCS.PushHint(opts.Remote, pub)
	emit(StepEvent{
		Kind:    StepPublish,
		Commit:  pub.FinalID,
		Message: fmt.Sprintf("published %d tags", len(pub.Tags)),
	})

	if opts.Push {
		if err := opts.VCS.Push(ctx, opts.Remote, pub.Ref, pub.Tags); err != nil {
			return nil, err
		}
		emit(StepEvent{
			Kind:    StepPush,
			Message: "pushed to remote",
		})
	}

	return &Result{
		Publish: pub,
		Commits: commits,
		Pushed:  opts.Push,
		Remote:  opts.Remote,
	}, nil
}

func commitLayerUpdates(
	ctx context.Context,
	sess vcs.Session,
	layer LayerPlan,
	checksums map[string]modsum.Checksums,
) (*CommitRecord, error) {
	sessFS := sess.FS()
	var changedFiles []string

	for _, mod := range layer.Modules {
		if len(mod.Deps) == 0 {
			continue
		}
		depUpdates := make(map[string]modsum.Checksums, len(mod.Deps))
		for _, depPath := range mod.Deps {
			if cs, ok := checksums[depPath]; ok {
				depUpdates[depPath] = cs
			}
		}
		if len(depUpdates) == 0 {
			continue
		}

		goModRel := moduleFile(mod.Dir, "go.mod")
		goSumRel := moduleFile(mod.Dir, "go.sum")

		origMod, err := fs.ReadFile(sessFS, goModRel)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", goModRel, err)
		}
		origSum, err := fs.ReadFile(sessFS, goSumRel)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("read %s: %w", goSumRel, err)
		}

		rewritten, err := modsum.RewriteModule(goModRel, origMod, origSum, depUpdates)
		if err != nil {
			return nil, fmt.Errorf("update %s: %w", mod.Path, err)
		}
		if rewritten.ModChanged {
			if err := sess.WriteFile(goModRel, rewritten.GoMod); err != nil {
				return nil, fmt.Errorf("write %s: %w", goModRel, err)
			}
			changedFiles = append(changedFiles, goModRel)
		}
		if rewritten.SumChanged {
			if err := sess.WriteFile(goSumRel, rewritten.GoSum); err != nil {
				return nil, fmt.Errorf("write %s: %w", goSumRel, err)
			}
			changedFiles = append(changedFiles, goSumRel)
		}
	}

	if len(changedFiles) == 0 {
		return nil, nil
	}

	slices.Sort(changedFiles)
	commitID, err := sess.Commit(ctx, changedFiles, vcs.CommitOptions{
		Message: layer.CommitMessage,
	})
	if err != nil {
		return nil, fmt.Errorf("commit layer %d updates: %w", layer.Index, err)
	}
	return &CommitRecord{
		Layer:   layer.Index,
		ID:      commitID,
		Message: layer.CommitMessage,
		Files:   changedFiles,
	}, nil
}

func moduleFile(modDir, name string) string {
	if modDir == "" || modDir == "." {
		return name
	}
	return path.Join(modDir, name)
}
