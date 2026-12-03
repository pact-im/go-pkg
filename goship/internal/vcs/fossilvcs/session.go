package fossilvcs

import (
	"context"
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
	repo   *Repo
	dir    string
	rev    vcs.Revision
	head   string
	tags   []preparedTag
	closed bool
}

func (s *session) FS() fs.FS {
	return os.DirFS(s.dir)
}

func (s *session) WriteFile(slashPath string, data []byte) error {
	return vcs.WriteDirFile(s.dir, slashPath, data)
}

func (s *session) Head(ctx context.Context) (string, error) {
	out, err := runFossil(ctx, s.repo.program, s.dir, "timeline", "-n", "1", "-F", "%H", "current")
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		if len(line) >= 10 {
			s.head = line
			return s.head, nil
		}
	}
	return s.head, nil
}

func (s *session) ListFiles(ctx context.Context, dir string) ([]vcs.FileEntry, error) {
	return listFiles(ctx, s.repo.program, s.dir, "current", dir)
}

func (s *session) Commit(ctx context.Context, files []string, opts vcs.CommitOptions) (string, error) {
	if len(files) == 0 {
		return s.head, nil
	}
	addArgs := append([]string{"add"}, files...)
	_, _ = runFossil(ctx, s.repo.program, s.dir, addArgs...)

	args := append(
		[]string{"commit", "--no-warnings", "--hash", "--nosync", "-m", opts.Message},
		files...,
	)
	if _, err := runFossil(ctx, s.repo.program, s.dir, args...); err != nil {
		return "", fmt.Errorf("fossil commit: %w", err)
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
	finalID, err := s.Head(ctx)
	if err != nil {
		return vcs.PublishResult{}, err
	}
	for _, t := range s.tags {
		args := []string{"tag", "add"}
		if s.repo.cfg.RawTags {
			args = append(args, "--raw")
		}
		args = append(args, t.name, t.commitID)
		if _, err := runFossil(ctx, s.repo.program, s.dir, args...); err != nil {
			return vcs.PublishResult{}, fmt.Errorf("fossil tag add %s: %w", t.name, err)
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
	_, _ = runFossil(context.Background(), s.repo.program, s.dir, "close", "--force")
	return os.RemoveAll(s.dir)
}
