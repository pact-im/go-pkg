package gitvcs

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"go.pact.im/x/goship/internal/vcs"
)

// Name is the backend identifier for Git.
const Name = "git"

const (
	defaultRev    = "HEAD"
	defaultRemote = "origin"
	headsPrefix   = "refs/heads/"
	tagsPrefix    = "refs/tags/"
)

// Config holds Git-specific options decoded from goship.json’s "vcs" object.
type Config struct {
	// Program overrides the git executable name or path passed to exec.LookPath
	// (default "git").
	Program string `json:"program,omitzero"`
	// Annotated creates annotated tags when true (default true) or lightweight
	// tags when false.
	Annotated *bool `json:"annotated,omitzero"`
	// Sign forces GPG/SSH signing when true, disables it when false, or
	// respects native git config (commit.gpgSign / tag.gpgSign) when nil.
	Sign *bool `json:"sign,omitzero"`
}

func (c Config) isAnnotated() bool {
	return c.Annotated == nil || *c.Annotated
}

// Opener returns a vcs.Opener for the Git backend using cfg.
func Opener(cfg Config) vcs.Opener {
	return vcs.Opener{
		Name: Name,
		Open: func(ctx context.Context, dir string) (vcs.VCS, error) {
			return Open(ctx, dir, cfg)
		},
	}
}

// Repo implements vcs.VCS for a Git repository (working tree or bare).
type Repo struct {
	root    string
	program string
	cfg     Config
	bare    bool
}

// Open locates the Git repository containing dir (including linked worktrees
// and bare repositories).
func Open(ctx context.Context, dir string, cfg Config) (vcs.VCS, error) {
	prog, err := exec.LookPath(cmp.Or(cfg.Program, Name))
	if err != nil {
		return nil, fmt.Errorf("git binary not found: %w", err)
	}
	if out, err := runGit(ctx, prog, dir, "rev-parse", "--show-toplevel"); err == nil {
		return &Repo{
			root:    filepath.Clean(strings.TrimSpace(out)),
			program: prog,
			cfg:     cfg,
		}, nil
	}
	isBare, err := runGit(ctx, prog, dir, "rev-parse", "--is-bare-repository")
	if err != nil || strings.TrimSpace(isBare) != "true" {
		return nil, fmt.Errorf("not a git repository: %w", err)
	}
	gitDir, err := runGit(ctx, prog, dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, fmt.Errorf("resolve bare git repository: %w", err)
	}
	return &Repo{
		root:    filepath.Clean(strings.TrimSpace(gitDir)),
		program: prog,
		cfg:     cfg,
		bare:    true,
	}, nil
}

// Name returns "git".
func (r *Repo) Name() string { return Name }

// Root returns the absolute path to the repository root.
func (r *Repo) Root() string { return r.root }

// ResolveRev resolves rev ("" defaults to HEAD) to a commit SHA and optional branch.
func (r *Repo) ResolveRev(ctx context.Context, rev string) (vcs.Revision, error) {
	rev = cmp.Or(rev, defaultRev)
	id, err := runGit(ctx, r.program, r.root, "rev-parse", "--verify", rev+"^{commit}")
	if err != nil {
		return vcs.Revision{}, fmt.Errorf("resolve revision %q: %w", rev, err)
	}
	res := vcs.Revision{ID: strings.TrimSpace(id)}

	switch rev {
	case defaultRev:
		if sym, err := runGit(ctx, r.program, r.root, "symbolic-ref", "-q", defaultRev); err == nil {
			res.Ref = strings.TrimSpace(sym)
			res.Label = strings.TrimPrefix(res.Ref, headsPrefix)
		}
	default:
		ref := rev
		if !strings.HasPrefix(ref, headsPrefix) {
			ref = headsPrefix + ref
		}
		if _, err := runGit(ctx, r.program, r.root, "show-ref", "--verify", "--quiet", ref); err == nil {
			res.Ref = ref
			res.Label = strings.TrimPrefix(ref, headsPrefix)
		}
	}
	return res, nil
}

// Tags returns all tags in the repository.
func (r *Repo) Tags(ctx context.Context) ([]string, error) {
	out, err := runGit(ctx, r.program, r.root, "tag", "--list")
	if err != nil {
		return nil, fmt.Errorf("list git tags: %w", err)
	}
	var tags []string
	for line := range strings.Lines(out) {
		if line = strings.TrimSpace(line); line != "" {
			tags = append(tags, line)
		}
	}
	return tags, nil
}

// ChangedFiles returns repo-relative slash paths changed between baseRev and
// targetRev under dir.
func (r *Repo) ChangedFiles(ctx context.Context, baseRev, targetRev, dir string) ([]string, error) {
	args := []string{"diff", "--name-only", "-z", baseRev + ".." + targetRev}
	if cleanDir := vcs.CleanRelDir(dir); cleanDir != "" {
		args = append(args, "--", cleanDir)
	}
	raw, err := runGitBytes(ctx, r.program, r.root, nil, args...)
	if err != nil {
		return nil, fmt.Errorf("git diff %s..%s: %w", baseRev, targetRev, err)
	}
	var files []string
	for entry := range bytes.SplitSeq(raw, []byte{0}) {
		if len(entry) > 0 {
			files = append(files, string(entry))
		}
	}
	return files, nil
}

// ListFiles returns all tracked blob files at rev under dir.
func (r *Repo) ListFiles(ctx context.Context, rev, dir string) ([]vcs.FileEntry, error) {
	return listFiles(ctx, r.program, r.root, rev, dir)
}

// ReadFile returns the contents of slashPath at rev.
func (r *Repo) ReadFile(ctx context.Context, rev, slashPath string) ([]byte, error) {
	spec := rev + ":" + vcs.CleanRelPath(slashPath)
	data, err := runGitBytes(ctx, r.program, r.root, nil, "cat-file", "blob", spec)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", spec, err)
	}
	return data, nil
}

// Export extracts the tracked tree at rev into destDir using a single
// "git archive" invocation.
func (r *Repo) Export(ctx context.Context, rev, destDir string) error {
	// Prevent Git on Windows from rewriting LF to CRLF on archive/checkout so
	// exported files and module zip checksums match cmd/go and x/mod/zip.
	// See https://go.googlesource.com/go/+/refs/tags/go1.16.5/src/cmd/go/internal/modfetch/codehost/git.go#826
	// and https://cs.opensource.google/go/x/mod/+/refs/tags/v0.42.0:zip/zip.go;l=660.
	cmd := exec.CommandContext(ctx, r.program,
		"-c", "core.autocrlf=input",
		"-c", "core.eol=lf",
		"archive", "--format=tar", rev,
	)
	cmd.Dir = r.root
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("git archive %s pipe: %w", rev, err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start git archive %s: %w", rev, err)
	}
	extractErr := vcs.ExtractTar(stdout, destDir, "")
	waitErr := cmd.Wait()
	if waitErr != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			waitErr = fmt.Errorf("%w: %s", waitErr, msg)
		}
	}
	if err := errors.Join(extractErr, waitErr); err != nil {
		return fmt.Errorf("git archive %s: %w", rev, err)
	}
	return nil
}

// Begin starts an isolated release session using a temporary detached git worktree.
func (r *Repo) Begin(ctx context.Context, rev vcs.Revision) (_ vcs.Session, retErr error) {
	tmpDir, err := os.MkdirTemp("", "goship-git-worktree-*")
	if err != nil {
		return nil, fmt.Errorf("create temp worktree dir: %w", err)
	}
	worktreeAdded := false
	defer func() {
		if retErr == nil {
			return
		}
		var vcsErr error
		if worktreeAdded {
			_, vcsErr = runGit(context.Background(), r.program, r.root, "worktree", "remove", "--force", tmpDir)
		}
		retErr = errors.Join(retErr, vcsErr, os.RemoveAll(tmpDir))
	}()
	// Disable CRLF conversion on checkout so module zip checksums hashed from
	// the temporary worktree match Git’s stored blobs on Windows.
	// See https://cs.opensource.google/go/x/mod/+/refs/tags/v0.42.0:zip/zip.go;l=660.
	if _, err := runGit(ctx, r.program, r.root,
		"-c", "core.autocrlf=input",
		"-c", "core.eol=lf",
		"worktree", "add", "--detach", tmpDir, rev.ID,
	); err != nil {
		return nil, fmt.Errorf("create git worktree at %s: %w", rev.ID, err)
	}
	worktreeAdded = true
	root, err := os.OpenRoot(tmpDir)
	if err != nil {
		return nil, fmt.Errorf("open git worktree root: %w", err)
	}
	return &session{
		repo:    r,
		dir:     tmpDir,
		root:    root,
		rev:     rev,
		head:    rev.ID,
		signing: r.defaultTagSign(ctx),
	}, nil
}

// Push pushes the branch (if non-empty) and tags to remote in a single command.
func (r *Repo) Push(ctx context.Context, remote, ref string, tags []string) error {
	remote = cmp.Or(remote, defaultRemote)
	args := []string{"push", remote}
	if ref != "" {
		args = append(args, ref)
	}
	for _, t := range tags {
		args = append(args, tagsPrefix+t)
	}
	if len(args) == 2 {
		return nil
	}
	if _, err := runGit(ctx, r.program, r.root, args...); err != nil {
		return fmt.Errorf("git push to %s: %w", remote, err)
	}
	return nil
}

// PushHint formats a git push command for res.
func (r *Repo) PushHint(remote string, res vcs.PublishResult) string {
	remote = cmp.Or(remote, defaultRemote)
	var parts []string
	if res.Label != "" {
		parts = append(parts, res.Label)
	}
	parts = append(parts, res.Tags...)
	if len(parts) == 0 {
		return ""
	}
	return fmt.Sprintf("git push %s %s", remote, strings.Join(parts, " "))
}

func (r *Repo) defaultTagSign(ctx context.Context) bool {
	out, err := runGit(ctx, r.program, r.root, "config", "--type=bool", "tag.gpgSign")
	return err == nil && strings.TrimSpace(out) == "true"
}

func listFiles(ctx context.Context, program, dir, rev, subDir string) ([]vcs.FileEntry, error) {
	args := []string{"ls-tree", "-r", "-z", "--full-tree", rev}
	if cleanDir := vcs.CleanRelDir(subDir); cleanDir != "" {
		args = append(args, "--", cleanDir)
	}
	raw, err := runGitBytes(ctx, program, dir, nil, args...)
	if err != nil {
		return nil, fmt.Errorf("git ls-tree %s: %w", rev, err)
	}
	var entries []vcs.FileEntry
	for rec := range bytes.SplitSeq(raw, []byte{0}) {
		if len(rec) == 0 {
			continue
		}
		meta, filePath, ok := bytes.Cut(rec, []byte{'\t'})
		if !ok {
			continue
		}
		fields := strings.Fields(string(meta))
		if len(fields) < 3 || fields[1] != "blob" {
			continue
		}
		modeVal, err := strconv.ParseUint(fields[0], 8, 32)
		if err != nil {
			continue
		}
		// Skip symlinks (mode 120000): Go module zips ignore symlinks.
		if modeVal&0o170000 == 0o120000 {
			continue
		}
		mode := vcs.FilePerm
		if modeVal&0o111 != 0 {
			mode = vcs.ExecPerm
		}
		entries = append(entries, vcs.FileEntry{
			Path: string(filePath),
			Mode: mode,
		})
	}
	return entries, nil
}

func runGit(ctx context.Context, program, dir string, args ...string) (string, error) {
	out, err := runGitBytes(ctx, program, dir, nil, args...)
	return string(out), err
}

func runGitBytes(ctx context.Context, program, dir string, stdin []byte, args ...string) ([]byte, error) {
	return vcs.RunCmd(ctx, dir, stdin, nil, program, args...)
}
