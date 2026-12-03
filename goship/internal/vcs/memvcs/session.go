package memvcs

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"testing/fstest"

	"go.pact.im/x/goship/internal/vcs"
)

type session struct {
	repo      *Repo
	rev       vcs.Revision
	head      string
	seq       int
	workFiles map[string][]byte
	headFiles map[string][]byte
	staged    map[string]Commit
	tags      map[string]string
	tagOrder  []string
}

func (s *session) FS() fs.FS {
	m := make(fstest.MapFS, len(s.workFiles))
	for p, data := range s.workFiles {
		m[p] = &fstest.MapFile{
			Data: bytes.Clone(data),
			Mode: fs.FileMode(0o644),
		}
	}
	return m
}

func (s *session) WriteFile(slashPath string, data []byte) error {
	s.workFiles[cleanPath(slashPath)] = bytes.Clone(data)
	return nil
}

func (s *session) Head(_ context.Context) (string, error) {
	return s.head, nil
}

func (s *session) ListFiles(_ context.Context, dir string) ([]vcs.FileEntry, error) {
	return listFromMap(s.headFiles, dir), nil
}

func (s *session) Commit(_ context.Context, files []string, opts vcs.CommitOptions) (string, error) {
	if len(files) == 0 {
		return s.head, nil
	}
	nextFiles := cloneFiles(s.headFiles)
	for _, f := range files {
		p := cleanPath(f)
		data, ok := s.workFiles[p]
		if !ok {
			return "", fmt.Errorf("memvcs: file %q not in working tree", p)
		}
		nextFiles[p] = bytes.Clone(data)
	}
	s.seq++
	id := fmt.Sprintf("mem-tx-%04d", s.seq)
	s.staged[id] = Commit{
		ID:      id,
		Parent:  s.head,
		Message: opts.Message,
		Files:   nextFiles,
	}
	s.head = id
	s.headFiles = nextFiles
	return id, nil
}

func (s *session) Tag(_ context.Context, name string, _ vcs.TagOptions) error {
	s.tags[name] = s.head
	s.tagOrder = append(s.tagOrder, name)
	return nil
}

func (s *session) Publish(_ context.Context) (vcs.PublishResult, error) {
	s.repo.mu.Lock()
	defer s.repo.mu.Unlock()

	if s.rev.Ref != "" && s.repo.refs[s.rev.Ref] != s.rev.ID {
		return vcs.PublishResult{}, fmt.Errorf("memvcs: ref %q moved during release", s.rev.Ref)
	}
	for name := range s.tags {
		if _, exists := s.repo.tags[name]; exists {
			return vcs.PublishResult{}, fmt.Errorf("memvcs: tag %q already exists", name)
		}
	}

	maps.Copy(s.repo.commits, s.staged)
	if s.rev.Ref != "" && s.head != s.rev.ID {
		s.repo.refs[s.rev.Ref] = s.head
	}
	maps.Copy(s.repo.tags, s.tags)

	return vcs.PublishResult{
		StartID: s.rev.ID,
		FinalID: s.head,
		Ref:     s.rev.Ref,
		Label:   s.rev.Label,
		Tags:    slices.Clone(s.tagOrder),
	}, nil
}

func (s *session) Close() error { return nil }
