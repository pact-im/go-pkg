package hgvcs

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"go.pact.im/x/goship/internal/vcs"
)

// Name is the backend identifier for Mercurial.
const Name = "hg"

const (
	defaultRev              = "."
	defaultTagCommitMessage = "chore: add release tags"
	syntheticTipTag         = "tip"
	hgtagsFile              = ".hgtags"
)

// Config holds Mercurial-specific options decoded from goship.json’s "vcs" object.
type Config struct {
	// Program overrides the hg executable name or path passed to exec.LookPath
	// (default "hg").
	Program string `json:"program,omitzero"`
	// TagCommitMessage is the commit message used for the single batched
	// .hgtags commit created during Publish.
	TagCommitMessage string `json:"tagCommitMessage,omitzero"`
}

func (c Config) tagCommitMessage() string {
	return cmp.Or(c.TagCommitMessage, defaultTagCommitMessage)
}

// Opener returns a vcs.Opener for the Mercurial backend using cfg.
func Opener(cfg Config) vcs.Opener {
	return vcs.Opener{
		Name: Name,
		Open: func(ctx context.Context, dir string) (vcs.VCS, error) {
			return Open(ctx, dir, cfg)
		},
	}
}

// Repo implements vcs.VCS for a Mercurial repository.
type Repo struct {
	root    string
	program string
	cfg     Config
}

// Open locates the Mercurial repository containing dir.
func Open(ctx context.Context, dir string, cfg Config) (vcs.VCS, error) {
	prog, err := exec.LookPath(cmp.Or(cfg.Program, Name))
	if err != nil {
		return nil, fmt.Errorf("hg binary not found: %w", err)
	}
	out, err := runHg(ctx, prog, dir, "root")
	if err != nil {
		return nil, fmt.Errorf("not a mercurial repository: %w", err)
	}
	return &Repo{
		root:    filepath.Clean(strings.TrimSpace(out)),
		program: prog,
		cfg:     cfg,
	}, nil
}

// Name returns "hg".
func (r *Repo) Name() string { return Name }

// Root returns the absolute path to the repository root.
func (r *Repo) Root() string { return r.root }

// ResolveRev resolves rev ("" defaults to ".").
func (r *Repo) ResolveRev(ctx context.Context, rev string) (vcs.Revision, error) {
	rev = cmp.Or(rev, defaultRev)
	out, err := runHg(ctx, r.program, r.root, "log", "-r", rev, "-T", "{node}\n{branch}\n{activebookmark}")
	if err != nil {
		return vcs.Revision{}, fmt.Errorf("resolve hg revision %q: %w", rev, err)
	}
	nodeLine, rest, _ := strings.Cut(strings.TrimRight(out, "\r\n"), "\n")
	node := strings.TrimSpace(nodeLine)
	if node == "" {
		return vcs.Revision{}, fmt.Errorf("resolve hg revision %q: empty output", rev)
	}
	branchLine, bmLine, _ := strings.Cut(rest, "\n")
	res := vcs.Revision{
		ID:    node,
		Label: strings.TrimSpace(branchLine),
	}
	if bookmark := strings.TrimSpace(bmLine); bookmark != "" {
		res.Ref = bookmark
		res.Label = bookmark
	}
	return res, nil
}

// Tags returns all non-synthetic tags in the repository (excluding "tip").
func (r *Repo) Tags(ctx context.Context) ([]string, error) {
	out, err := runHg(ctx, r.program, r.root, "tags", "-q")
	if err != nil {
		return nil, fmt.Errorf("list hg tags: %w", err)
	}
	var tags []string
	for line := range strings.Lines(out) {
		if line = strings.TrimSpace(line); line != "" && line != "tip" {
			tags = append(tags, line)
		}
	}
	return tags, nil
}

// ChangedFiles returns repo-relative slash paths changed between baseRev and
// targetRev under dir.
func (r *Repo) ChangedFiles(ctx context.Context, baseRev, targetRev, dir string) ([]string, error) {
	args := []string{"status", "--rev", baseRev, "--rev", targetRev, "--no-status", "-0"}
	if clean := vcs.CleanRelDir(dir); clean != "" {
		args = append(args, clean)
	}
	raw, err := runHgBytes(ctx, r.program, r.root, args...)
	if err != nil {
		return nil, fmt.Errorf("hg status %s..%s: %w", baseRev, targetRev, err)
	}
	var files []string
	for entry := range bytes.SplitSeq(raw, []byte{0}) {
		if len(entry) > 0 {
			files = append(files, filepath.ToSlash(string(entry)))
		}
	}
	return files, nil
}

// ListFiles returns all tracked files at rev under dir.
func (r *Repo) ListFiles(ctx context.Context, rev, dir string) ([]vcs.FileEntry, error) {
	return listFiles(ctx, r.program, r.root, rev, dir)
}

// ReadFile returns the contents of slashPath at rev.
func (r *Repo) ReadFile(ctx context.Context, rev, slashPath string) ([]byte, error) {
	p := vcs.CleanRelPath(slashPath)
	data, err := runHgBytes(ctx, r.program, r.root, "cat", "-r", rev, "--", p)
	if err != nil {
		return nil, fmt.Errorf("hg cat %s@%s: %w", p, rev, err)
	}
	return data, nil
}

// Export extracts the tracked tree at rev into destDir using a single
// "hg archive" invocation.
func (r *Repo) Export(ctx context.Context, rev, destDir string) error {
	if _, err := runHg(ctx, r.program, r.root, "archive", "-r", rev, "-t", "files", destDir); err != nil {
		return fmt.Errorf("hg archive %s: %w", rev, err)
	}
	return nil
}

// Begin creates an isolated temporary Mercurial clone updated to rev.ID.
func (r *Repo) Begin(ctx context.Context, rev vcs.Revision) (_ vcs.Session, retErr error) {
	tmpDir, err := os.MkdirTemp("", "goship-hg-clone-*")
	if err != nil {
		return nil, fmt.Errorf("create temp hg clone dir: %w", err)
	}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, os.RemoveAll(tmpDir))
		}
	}()
	if _, err := runHg(ctx, r.program, r.root, "clone", "--noupdate", r.root, tmpDir); err != nil {
		return nil, fmt.Errorf("hg clone: %w", err)
	}
	if _, err := runHg(ctx, r.program, tmpDir, "update", "-r", rev.ID); err != nil {
		return nil, fmt.Errorf("hg update %s: %w", rev.ID, err)
	}
	root, err := os.OpenRoot(tmpDir)
	if err != nil {
		return nil, fmt.Errorf("open hg clone root: %w", err)
	}
	username, _ := runHg(ctx, r.program, r.root, "config", "ui.username")
	return &session{
		repo:     r,
		dir:      tmpDir,
		root:     root,
		rev:      rev,
		head:     rev.ID,
		username: strings.TrimSpace(username),
	}, nil
}

// Push pushes commits and tags to remote (empty uses Mercurial’s "default").
func (r *Repo) Push(ctx context.Context, remote, _ string, _ []string) error {
	args := []string{"push"}
	if remote != "" {
		args = append(args, remote)
	}
	if _, err := runHg(ctx, r.program, r.root, args...); err != nil {
		return fmt.Errorf("hg push: %w", err)
	}
	return nil
}

// PushHint formats an hg push command hint.
func (r *Repo) PushHint(remote string, _ vcs.PublishResult) string {
	if remote != "" {
		return "hg push " + remote
	}
	return "hg push"
}

func listFiles(ctx context.Context, program, dir, rev, subDir string) ([]vcs.FileEntry, error) {
	args := []string{"files", "-r", rev, "-0"}
	if clean := vcs.CleanRelDir(subDir); clean != "" {
		args = append(args, clean)
	}
	raw, err := runHgBytes(ctx, program, dir, args...)
	if err != nil {
		return nil, fmt.Errorf("hg files -r %s: %w", rev, err)
	}
	var entries []vcs.FileEntry
	for rec := range bytes.SplitSeq(raw, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		entries = append(entries, vcs.FileEntry{
			Path: filepath.ToSlash(string(rec)),
			Mode: vcs.FilePerm,
		})
	}
	return entries, nil
}

func runHg(ctx context.Context, program, dir string, args ...string) (string, error) {
	out, err := runHgBytes(ctx, program, dir, args...)
	return string(out), err
}

func runHgBytes(ctx context.Context, program, dir string, args ...string) ([]byte, error) {
	return vcs.RunCmd(ctx, dir, nil, []string{"HGPLAIN=1"}, program, args...)
}
