package gitvcs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"go.pact.im/x/goship/internal/vcs"
)

type preparedTag struct {
	name     string
	commitID string
	message  string
}

type session struct {
	repo    *Repo
	dir     string
	root    *os.Root
	rev     vcs.Revision
	head    string
	tags    []preparedTag
	signing bool
	closed  bool
}

func (s *session) FS() fs.FS {
	return s.root.FS()
}

func (s *session) WriteFile(slashPath string, data []byte) error {
	return vcs.WriteRootFile(s.root, slashPath, data)
}

func (s *session) Head(ctx context.Context) (string, error) {
	out, err := runGit(ctx, s.repo.program, s.dir, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	s.head = strings.TrimSpace(out)
	return s.head, nil
}

func (s *session) ListFiles(ctx context.Context, dir string) ([]vcs.FileEntry, error) {
	return listFiles(ctx, s.repo.program, s.dir, "HEAD", dir)
}

func (s *session) Commit(ctx context.Context, files []string, opts vcs.CommitOptions) (string, error) {
	if len(files) == 0 {
		return s.head, nil
	}
	addArgs := append([]string{"add", "--"}, files...)
	if _, err := runGit(ctx, s.repo.program, s.dir, addArgs...); err != nil {
		return "", fmt.Errorf("git add: %w", err)
	}

	commitArgs := []string{"commit", "-m", opts.Message}
	if s.repo.cfg.Sign != nil {
		if *s.repo.cfg.Sign {
			commitArgs = append(commitArgs, "-S")
		} else {
			commitArgs = append(commitArgs, "--no-gpg-sign")
		}
	}
	if _, err := runGit(ctx, s.repo.program, s.dir, commitArgs...); err != nil {
		return "", fmt.Errorf("git commit: %w", err)
	}
	return s.Head(ctx)
}

func (s *session) Tag(ctx context.Context, name string, opts vcs.TagOptions) error {
	head, err := s.Head(ctx)
	if err != nil {
		return err
	}
	s.tags = append(s.tags, preparedTag{
		name:     name,
		commitID: head,
		message:  opts.Message,
	})
	return nil
}

func (s *session) Publish(ctx context.Context) (vcs.PublishResult, error) {
	finalID, err := s.Head(ctx)
	if err != nil {
		return vcs.PublishResult{}, err
	}

	var batch bytes.Buffer
	var signedTags []preparedTag

	checkedOutBranch := ""
	if !s.repo.bare {
		if sym, err := runGit(ctx, s.repo.program, s.repo.root, "symbolic-ref", "-q", "HEAD"); err == nil {
			checkedOutBranch = strings.TrimSpace(sym)
		}
	}

	hasNewCommits := s.rev.Ref != "" && finalID != s.rev.ID
	advanceBranchInBatch := hasNewCommits && s.rev.Ref != checkedOutBranch
	advanceCheckedOutBranch := hasNewCommits && s.rev.Ref == checkedOutBranch

	if advanceBranchInBatch {
		fmt.Fprintf(&batch, "update %s %s %s\n", s.rev.Ref, finalID, s.rev.ID)
	}

	annotated := s.repo.cfg.isAnnotated()
	useSign := s.signing
	if s.repo.cfg.Sign != nil {
		useSign = *s.repo.cfg.Sign
	}

	for _, t := range s.tags {
		switch {
		case !annotated:
			fmt.Fprintf(&batch, "create refs/tags/%s %s\n", t.name, t.commitID)
		case useSign:
			signedTags = append(signedTags, t)
		default:
			objID, err := s.makeAnnotatedTagObject(ctx, t)
			if err != nil {
				return vcs.PublishResult{}, err
			}
			fmt.Fprintf(&batch, "create refs/tags/%s %s\n", t.name, objID)
		}
	}

	if advanceCheckedOutBranch {
		if _, err := runGit(ctx, s.repo.program, s.repo.root, "merge", "--ff-only", finalID); err != nil {
			return vcs.PublishResult{}, fmt.Errorf("fast-forward %s to %s: %w", s.rev.Label, finalID, err)
		}
	}

	if batch.Len() > 0 {
		if _, err := runGitBytes(ctx, s.repo.program, s.repo.root, batch.Bytes(), "update-ref", "--stdin"); err != nil {
			return vcs.PublishResult{}, fmt.Errorf("atomic ref update: %w", err)
		}
	}

	for _, t := range signedTags {
		if _, err := runGit(ctx, s.repo.program, s.repo.root, "tag", "-a", "-s", "-m", t.message, t.name, t.commitID); err != nil {
			return vcs.PublishResult{}, fmt.Errorf("create signed tag %s: %w", t.name, err)
		}
	}

	tagNames := make([]string, len(s.tags))
	for i, t := range s.tags {
		tagNames[i] = t.name
	}
	return vcs.PublishResult{
		StartID: s.rev.ID,
		FinalID: finalID,
		Ref:     s.rev.Ref,
		Label:   s.rev.Label,
		Tags:    tagNames,
	}, nil
}

func (s *session) makeAnnotatedTagObject(ctx context.Context, t preparedTag) (string, error) {
	ident, err := runGit(ctx, s.repo.program, s.repo.root, "var", "GIT_COMMITTER_IDENT")
	if err != nil {
		return "", fmt.Errorf("resolve git committer identity: %w", err)
	}
	var payload bytes.Buffer
	fmt.Fprintf(&payload, "object %s\n", t.commitID)
	payload.WriteString("type commit\n")
	fmt.Fprintf(&payload, "tag %s\n", t.name)
	fmt.Fprintf(&payload, "tagger %s\n", strings.TrimSpace(ident))
	payload.WriteByte('\n')
	payload.WriteString(t.message)
	if !strings.HasSuffix(t.message, "\n") {
		payload.WriteByte('\n')
	}

	out, err := runGitBytes(ctx, s.repo.program, s.repo.root, payload.Bytes(), "mktag")
	if err != nil {
		return "", fmt.Errorf("create tag object for %s: %w", t.name, err)
	}
	return strings.TrimSpace(string(out)), nil
}

func (s *session) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	rootErr := s.root.Close()
	_, vcsErr := runGit(context.Background(), s.repo.program, s.repo.root, "worktree", "remove", "--force", s.dir)
	rmErr := os.RemoveAll(s.dir)
	return errors.Join(rootErr, vcsErr, rmErr)
}
