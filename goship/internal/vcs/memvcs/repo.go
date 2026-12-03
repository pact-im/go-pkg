package memvcs

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"sync"

	"go.pact.im/x/goship/internal/vcs"
)

// Name is the backend identifier for the in-memory VCS.
const Name = "mem"

// Commit represents an immutable revision stored in a memvcs Repo.
type Commit struct {
	ID      string
	Parent  string
	Message string
	Files   map[string][]byte
}

// PushRecord records a Push call made against a memvcs Repo.
type PushRecord struct {
	Remote string
	Ref    string
	Tags   []string
}

// Repo is a pure in-memory implementation of vcs.VCS.
type Repo struct {
	mu      sync.Mutex
	root    string
	seq     int
	headRef string
	refs    map[string]string // ref -> commit ID
	commits map[string]Commit // commit ID -> Commit
	tags    map[string]string // tag -> commit ID
	pushes  []PushRecord
}

// New creates an in-memory Repo initialized with a single commit on branch
// "main" containing initialFiles (repo-relative slash paths).
func New(initialFiles map[string][]byte) *Repo {
	r := &Repo{
		root:    "/mem",
		headRef: "main",
		refs:    make(map[string]string),
		commits: make(map[string]Commit),
		tags:    make(map[string]string),
	}
	r.commitLocked("initial commit", cloneFiles(initialFiles))
	return r
}

func (r *Repo) commitLocked(msg string, files map[string][]byte) string {
	r.seq++
	id := fmt.Sprintf("mem-%04d", r.seq)
	parent := r.refs[r.headRef]
	r.commits[id] = Commit{
		ID:      id,
		Parent:  parent,
		Message: msg,
		Files:   files,
	}
	r.refs[r.headRef] = id
	return id
}

// CommitFiles adds a new commit on the current branch (useful in tests).
func (r *Repo) CommitFiles(msg string, updates map[string][]byte) string {
	r.mu.Lock()
	defer r.mu.Unlock()

	cur := cloneFiles(r.commits[r.refs[r.headRef]].Files)
	for p, data := range updates {
		cur[cleanPath(p)] = bytes.Clone(data)
	}
	return r.commitLocked(msg, cur)
}

// AddTag creates a tag pointing at rev (or current head if empty).
func (r *Repo) AddTag(name, rev string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.tags[name] = cmp.Or(rev, r.refs[r.headRef])
}

// Pushes returns a copy of all Push calls recorded by this Repo.
func (r *Repo) Pushes() []PushRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.pushes)
}

// Name returns "mem".
func (r *Repo) Name() string { return Name }

// Root returns the synthetic root path "/mem".
func (r *Repo) Root() string { return r.root }

// ResolveRev resolves rev (empty resolves the current branch).
func (r *Repo) ResolveRev(_ context.Context, rev string) (vcs.Revision, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if rev == "" || rev == r.headRef {
		return vcs.Revision{
			ID:    r.refs[r.headRef],
			Ref:   r.headRef,
			Label: r.headRef,
		}, nil
	}
	if id, ok := r.refs[rev]; ok {
		return vcs.Revision{ID: id, Ref: rev, Label: rev}, nil
	}
	if id, ok := r.tags[rev]; ok {
		return vcs.Revision{ID: id}, nil
	}
	if _, ok := r.commits[rev]; ok {
		return vcs.Revision{ID: rev}, nil
	}
	return vcs.Revision{}, fmt.Errorf("memvcs: unknown revision %q", rev)
}

// Tags returns all tags in sorted order.
func (r *Repo) Tags(_ context.Context) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	return slices.Sorted(maps.Keys(r.tags)), nil
}

// ChangedFiles returns repo-relative slash paths whose contents differ between
// baseRev and targetRev under dir.
func (r *Repo) ChangedFiles(_ context.Context, baseRev, targetRev, dir string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	baseID, ok := r.resolveIDLocked(baseRev)
	if !ok {
		return nil, fmt.Errorf("memvcs: unknown base revision %q", baseRev)
	}
	targetID, ok := r.resolveIDLocked(targetRev)
	if !ok {
		return nil, fmt.Errorf("memvcs: unknown target revision %q", targetRev)
	}

	baseFiles := r.commits[baseID].Files
	targetFiles := r.commits[targetID].Files
	prefix := dirPrefix(dir)

	allPaths := make(map[string]bool)
	for p := range baseFiles {
		allPaths[p] = true
	}
	for p := range targetFiles {
		allPaths[p] = true
	}

	var changed []string
	for p := range allPaths {
		if prefix != "" && !strings.HasPrefix(p, prefix) {
			continue
		}
		a, okA := baseFiles[p]
		b, okB := targetFiles[p]
		if okA != okB || !bytes.Equal(a, b) {
			changed = append(changed, p)
		}
	}
	slices.Sort(changed)
	return changed, nil
}

// ListFiles returns all tracked files at rev under dir.
func (r *Repo) ListFiles(_ context.Context, rev, dir string) ([]vcs.FileEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	id, ok := r.resolveIDLocked(rev)
	if !ok {
		return nil, fmt.Errorf("memvcs: unknown revision %q", rev)
	}
	return listFromMap(r.commits[id].Files, dir), nil
}

// ReadFile reads slashPath at rev.
func (r *Repo) ReadFile(_ context.Context, rev, slashPath string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	id, ok := r.resolveIDLocked(rev)
	if !ok {
		return nil, fmt.Errorf("memvcs: unknown revision %q", rev)
	}
	data, ok := r.commits[id].Files[cleanPath(slashPath)]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return bytes.Clone(data), nil
}

// Begin starts an isolated in-memory transaction rooted at rev.
func (r *Repo) Begin(_ context.Context, rev vcs.Revision) (vcs.Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	c, ok := r.commits[rev.ID]
	if !ok {
		return nil, fmt.Errorf("memvcs: unknown revision %q", rev.ID)
	}
	return &session{
		repo:      r,
		rev:       rev,
		head:      rev.ID,
		workFiles: cloneFiles(c.Files),
		headFiles: cloneFiles(c.Files),
		staged:    make(map[string]Commit),
		tags:      make(map[string]string),
	}, nil
}

// Push records a push operation in memory.
func (r *Repo) Push(_ context.Context, remote, ref string, tags []string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.pushes = append(r.pushes, PushRecord{
		Remote: cmp.Or(remote, "default"),
		Ref:    ref,
		Tags:   slices.Clone(tags),
	})
	return nil
}

// PushHint returns a descriptive hint for memvcs.
func (r *Repo) PushHint(remote string, res vcs.PublishResult) string {
	return fmt.Sprintf("mem push %s (%d tags)", cmp.Or(remote, "default"), len(res.Tags))
}

func (r *Repo) resolveIDLocked(rev string) (string, bool) {
	if rev == "" {
		return r.refs[r.headRef], true
	}
	if _, ok := r.commits[rev]; ok {
		return rev, true
	}
	if id, ok := r.tags[rev]; ok {
		return id, true
	}
	if id, ok := r.refs[rev]; ok {
		return id, true
	}
	return "", false
}

func listFromMap(files map[string][]byte, dir string) []vcs.FileEntry {
	prefix := dirPrefix(dir)
	var entries []vcs.FileEntry
	for p := range files {
		if prefix != "" && !strings.HasPrefix(p, prefix) {
			continue
		}
		entries = append(entries, vcs.FileEntry{
			Path: p,
			Mode: fs.FileMode(0o644),
		})
	}
	slices.SortFunc(entries, func(a, b vcs.FileEntry) int {
		return strings.Compare(a.Path, b.Path)
	})
	return entries
}

func cloneFiles(src map[string][]byte) map[string][]byte {
	out := make(map[string][]byte, len(src))
	for k, v := range src {
		out[cleanPath(k)] = bytes.Clone(v)
	}
	return out
}

func cleanPath(p string) string {
	return vcs.CleanRelPath(p)
}

func dirPrefix(dir string) string {
	return vcs.DirPrefix(dir)
}
