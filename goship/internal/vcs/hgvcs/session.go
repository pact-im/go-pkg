package hgvcs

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
}

type session struct {
	repo     *Repo
	dir      string
	root     *os.Root
	rev      vcs.Revision
	head     string
	username string
	tags     []preparedTag
	closed   bool
}

func (s *session) FS() fs.FS {
	return s.root.FS()
}

func (s *session) WriteFile(slashPath string, data []byte) error {
	return vcs.WriteRootFile(s.root, slashPath, data)
}

func (s *session) Head(ctx context.Context) (string, error) {
	out, err := runHg(ctx, s.repo.program, s.dir, "log", "-r", ".", "-T", "{node}")
	if err != nil {
		return "", err
	}
	s.head = strings.TrimSpace(out)
	return s.head, nil
}

func (s *session) ListFiles(ctx context.Context, dir string) ([]vcs.FileEntry, error) {
	return listFiles(ctx, s.repo.program, s.dir, ".", dir)
}

func (s *session) Commit(ctx context.Context, files []string, opts vcs.CommitOptions) (string, error) {
	if len(files) == 0 {
		return s.head, nil
	}
	// Ensure newly created files (such as go.sum) are tracked before committing.
	addArgs := append([]string{"add", "--"}, files...)
	_, _ = runHg(ctx, s.repo.program, s.dir, addArgs...)

	args := []string{"commit", "-m", opts.Message}
	if s.username != "" {
		args = append(args, "-u", s.username)
	}
	args = append(args, "--")
	args = append(args, files...)
	if _, err := runHg(ctx, s.repo.program, s.dir, args...); err != nil {
		return "", fmt.Errorf("hg commit: %w", err)
	}
	return s.Head(ctx)
}

func (s *session) Tag(ctx context.Context, name string, _ vcs.TagOptions) error {
	head, err := s.Head(ctx)
	if err != nil {
		return err
	}
	s.tags = append(s.tags, preparedTag{name: name, commitID: head})
	return nil
}

func (s *session) Publish(ctx context.Context) (vcs.PublishResult, error) {
	// Batch all tags into a single .hgtags commit pointing each tag at its
	// exact layer commit node.
	if len(s.tags) > 0 {
		existing, err := s.root.ReadFile(hgtagsFile)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return vcs.PublishResult{}, fmt.Errorf("read %s: %w", hgtagsFile, err)
		}
		var buf bytes.Buffer
		buf.Write(existing)
		if len(existing) > 0 && existing[len(existing)-1] != '\n' {
			buf.WriteByte('\n')
		}
		for _, t := range s.tags {
			fmt.Fprintf(&buf, "%s %s\n", t.commitID, t.name)
		}
		if err := s.root.WriteFile(hgtagsFile, buf.Bytes(), vcs.FilePerm); err != nil {
			return vcs.PublishResult{}, fmt.Errorf("write %s: %w", hgtagsFile, err)
		}
		_, _ = runHg(ctx, s.repo.program, s.dir, "add", hgtagsFile)
		tagCommitArgs := []string{"commit", "-m", s.repo.cfg.tagCommitMessage()}
		if s.username != "" {
			tagCommitArgs = append(tagCommitArgs, "-u", s.username)
		}
		tagCommitArgs = append(tagCommitArgs, hgtagsFile)
		if _, err := runHg(ctx, s.repo.program, s.dir, tagCommitArgs...); err != nil {
			return vcs.PublishResult{}, fmt.Errorf("commit %s: %w", hgtagsFile, err)
		}
	}

	finalID, err := s.Head(ctx)
	if err != nil {
		return vcs.PublishResult{}, err
	}

	if finalID != s.rev.ID {
		if _, err := runHg(ctx, s.repo.program, s.repo.root, "pull", s.dir); err != nil {
			return vcs.PublishResult{}, fmt.Errorf("hg pull from release clone: %w", err)
		}
		if s.rev.Ref != "" {
			if _, err := runHg(ctx, s.repo.program, s.repo.root, "bookmark", "-f", "-r", finalID, s.rev.Ref); err != nil {
				return vcs.PublishResult{}, fmt.Errorf("update hg bookmark %s: %w", s.rev.Ref, err)
			}
		}
		// Update main working copy if it is clean and currently at startID.
		if cur, err := runHg(ctx, s.repo.program, s.repo.root, "log", "-r", ".", "-T", "{node}"); err == nil &&
			strings.TrimSpace(cur) == s.rev.ID {
			if status, err := runHg(ctx, s.repo.program, s.repo.root, "status", "-mard"); err == nil &&
				strings.TrimSpace(status) == "" {
				_, _ = runHg(ctx, s.repo.program, s.repo.root, "update", "-r", finalID)
			}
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

func (s *session) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	rootErr := s.root.Close()
	rmErr := os.RemoveAll(s.dir)
	return errors.Join(rootErr, rmErr)
}
