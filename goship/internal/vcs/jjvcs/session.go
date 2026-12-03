package jjvcs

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
	repo   *Repo
	dir    string
	root   *os.Root
	wsName string
	rev    vcs.Revision
	head   string
	tags   []preparedTag
	closed bool
}

func (s *session) FS() fs.FS {
	return s.root.FS()
}

func (s *session) WriteFile(slashPath string, data []byte) error {
	return vcs.WriteRootFile(s.root, slashPath, data)
}

func (s *session) Head(_ context.Context) (string, error) {
	return s.head, nil
}

func (s *session) ListFiles(ctx context.Context, dir string) ([]vcs.FileEntry, error) {
	return listFiles(ctx, s.repo.program, s.dir, s.head, dir)
}

func (s *session) Commit(ctx context.Context, files []string, opts vcs.CommitOptions) (string, error) {
	if len(files) == 0 {
		return s.head, nil
	}
	args := append([]string{"commit", "-m", opts.Message}, files...)
	if _, err := runJJ(ctx, s.repo.program, s.dir, args...); err != nil {
		return "", fmt.Errorf("jj commit: %w", err)
	}
	out, err := runJJ(ctx, s.repo.program, s.dir, "log", "-r", "@-", "--no-graph", "-T", "commit_id")
	if err != nil {
		return "", fmt.Errorf("resolve committed jj revision: %w", err)
	}
	s.head = strings.TrimSpace(out)
	return s.head, nil
}

func (s *session) Tag(_ context.Context, name string, opts vcs.TagOptions) error {
	s.tags = append(s.tags, preparedTag{
		name:     name,
		commitID: s.head,
		message:  opts.Message,
	})
	return nil
}

func (s *session) Publish(ctx context.Context) (vcs.PublishResult, error) {
	if s.rev.Ref != "" && s.head != s.rev.ID {
		if _, err := runJJ(ctx, s.repo.program, s.repo.root, "bookmark", "set", s.rev.Ref, "-r", s.head); err != nil {
			return vcs.PublishResult{}, fmt.Errorf("update jj bookmark %s: %w", s.rev.Ref, err)
		}
	}

	if len(s.tags) > 0 {
		if s.repo.gitDir == "" {
			return vcs.PublishResult{}, fmt.Errorf("jj publish tags: underlying git store not found")
		}
		// Export JJ commits into the underlying Git store before tagging.
		if _, err := runJJ(ctx, s.repo.program, s.repo.root, "git", "export"); err != nil {
			return vcs.PublishResult{}, fmt.Errorf("jj git export: %w", err)
		}

		var batch bytes.Buffer
		annotated := s.repo.cfg.isAnnotated()
		useSign := s.repo.cfg.Sign != nil && *s.repo.cfg.Sign

		for _, t := range s.tags {
			switch {
			case !annotated:
				fmt.Fprintf(&batch, "create refs/tags/%s %s\n", t.name, t.commitID)
			case useSign:
				if _, err := runGitBytes(ctx, s.repo.gitProgram, s.repo.root, nil, "--git-dir", s.repo.gitDir, "tag", "-a", "-s", "-m", t.message, t.name, t.commitID); err != nil {
					return vcs.PublishResult{}, fmt.Errorf("create signed tag %s: %w", t.name, err)
				}
			default:
				objID, err := s.makeAnnotatedTagObject(ctx, t)
				if err != nil {
					return vcs.PublishResult{}, err
				}
				fmt.Fprintf(&batch, "create refs/tags/%s %s\n", t.name, objID)
			}
		}
		if batch.Len() > 0 {
			if _, err := runGitBytes(ctx, s.repo.gitProgram, s.repo.root, batch.Bytes(), "--git-dir", s.repo.gitDir, "update-ref", "--stdin"); err != nil {
				return vcs.PublishResult{}, fmt.Errorf("atomic tag update in jj git store: %w", err)
			}
		}
		if _, err := runJJ(ctx, s.repo.program, s.repo.root, "git", "import"); err != nil {
			return vcs.PublishResult{}, fmt.Errorf("jj git import: %w", err)
		}
	}

	tagNames := make([]string, len(s.tags))
	for i, t := range s.tags {
		tagNames[i] = t.name
	}
	return vcs.PublishResult{
		StartID: s.rev.ID,
		FinalID: s.head,
		Ref:     s.rev.Ref,
		Label:   s.rev.Label,
		Tags:    tagNames,
	}, nil
}

func (s *session) makeAnnotatedTagObject(ctx context.Context, t preparedTag) (string, error) {
	ident, err := runGitBytes(ctx, s.repo.gitProgram, s.repo.root, nil, "--git-dir", s.repo.gitDir, "var", "GIT_COMMITTER_IDENT")
	if err != nil {
		return "", fmt.Errorf("resolve committer identity: %w", err)
	}
	var payload bytes.Buffer
	fmt.Fprintf(&payload, "object %s\n", t.commitID)
	payload.WriteString("type commit\n")
	fmt.Fprintf(&payload, "tag %s\n", t.name)
	fmt.Fprintf(&payload, "tagger %s\n", strings.TrimSpace(string(ident)))
	payload.WriteByte('\n')
	payload.WriteString(t.message)
	if !strings.HasSuffix(t.message, "\n") {
		payload.WriteByte('\n')
	}
	out, err := runGitBytes(ctx, s.repo.gitProgram, s.repo.root, payload.Bytes(), "--git-dir", s.repo.gitDir, "mktag")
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
	_, vcsErr := runJJ(context.Background(), s.repo.program, s.repo.root, "workspace", "forget", s.wsName)
	rmErr := os.RemoveAll(s.dir)
	return errors.Join(rootErr, vcsErr, rmErr)
}
