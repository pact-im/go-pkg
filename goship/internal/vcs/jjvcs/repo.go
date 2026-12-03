package jjvcs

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

// Name is the backend identifier for Jujutsu.
const Name = "jj"

const (
	defaultRev    = "@"
	defaultRemote = "origin"
)

// Config holds Jujutsu-specific options decoded from goship.json’s "vcs" object.
type Config struct {
	// Program overrides the jj executable name or path passed to exec.LookPath
	// (default "jj").
	Program string `json:"program,omitzero"`
	// GitProgram overrides the git executable name or path passed to
	// exec.LookPath when writing or pushing tags in the underlying Git store
	// (default "git").
	GitProgram string `json:"gitProgram,omitzero"`
	// Annotated creates annotated Git tags in the underlying Git store when
	// true (default true) or lightweight tags when false.
	Annotated *bool `json:"annotated,omitzero"`
	// Sign signs Git tag objects when true.
	Sign *bool `json:"sign,omitzero"`
}

func (c Config) isAnnotated() bool {
	return c.Annotated == nil || *c.Annotated
}

// Opener returns a vcs.Opener for the Jujutsu backend using cfg.
func Opener(cfg Config) vcs.Opener {
	return vcs.Opener{
		Name: Name,
		Open: func(ctx context.Context, dir string) (vcs.VCS, error) {
			return Open(ctx, dir, cfg)
		},
	}
}

// Repo implements vcs.VCS for a Jujutsu repository.
type Repo struct {
	root       string
	gitDir     string
	program    string
	gitProgram string
	cfg        Config
}

// Open locates the Jujutsu repository containing dir.
func Open(ctx context.Context, dir string, cfg Config) (vcs.VCS, error) {
	prog, err := exec.LookPath(cmp.Or(cfg.Program, Name))
	if err != nil {
		return nil, fmt.Errorf("jj binary not found: %w", err)
	}
	var gitProg string
	if cfg.GitProgram != "" {
		gitProg, err = exec.LookPath(cfg.GitProgram)
		if err != nil {
			return nil, fmt.Errorf("git binary not found: %w", err)
		}
	} else if p, err := exec.LookPath("git"); err == nil {
		gitProg = p
	} else {
		gitProg = "git"
	}
	out, err := runJJ(ctx, prog, dir, "root")
	if err != nil {
		return nil, fmt.Errorf("not a jujutsu repository: %w", err)
	}
	root := filepath.Clean(strings.TrimSpace(out))
	gitDir, _ := resolveGitDir(ctx, prog, root)
	return &Repo{
		root:       root,
		gitDir:     gitDir,
		program:    prog,
		gitProgram: gitProg,
		cfg:        cfg,
	}, nil
}

func resolveGitDir(ctx context.Context, program, root string) (string, error) {
	out, err := runJJ(ctx, program, root, "git", "root")
	if err == nil && strings.TrimSpace(out) != "" {
		return filepath.Clean(strings.TrimSpace(out)), nil
	}
	// Fallback to colocated .git or internal .jj/repo/store/git.
	for _, candidate := range []string{
		filepath.Join(root, ".git"),
		filepath.Join(root, ".jj", "repo", "store", "git"),
	} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("could not locate jj git store")
}

// Name returns "jj".
func (r *Repo) Name() string { return Name }

// Root returns the absolute path to the repository root.
func (r *Repo) Root() string { return r.root }

// ResolveRev resolves rev ("" defaults to "@").
func (r *Repo) ResolveRev(ctx context.Context, rev string) (vcs.Revision, error) {
	rev = cmp.Or(rev, defaultRev)
	tmpl := `commit_id ++ "\n" ++ local_bookmarks.map(|b| b.name()).join(",")`
	out, err := runJJ(ctx, r.program, r.root, "log", "-r", rev, "--no-graph", "-T", tmpl)
	if err != nil {
		return vcs.Revision{}, fmt.Errorf("resolve jj revision %q: %w", rev, err)
	}
	commitLine, bmLine, hasBM := strings.Cut(strings.TrimRight(out, "\r\n"), "\n")
	commitID := strings.TrimSpace(commitLine)
	if commitID == "" {
		return vcs.Revision{}, fmt.Errorf("resolve jj revision %q: empty output", rev)
	}
	res := vcs.Revision{ID: commitID}
	if hasBM {
		var first string
		for bm := range strings.SplitSeq(strings.TrimSpace(bmLine), ",") {
			bm = strings.TrimSpace(bm)
			if bm == "" {
				continue
			}
			if first == "" {
				first = bm
			}
			if bm == rev {
				res.Ref = bm
				res.Label = bm
				break
			}
		}
		if res.Ref == "" && rev == defaultRev && first != "" {
			res.Ref = first
			res.Label = first
		}
	}
	return res, nil
}

// Tags returns all tags in the repository.
func (r *Repo) Tags(ctx context.Context) ([]string, error) {
	out, err := runJJ(ctx, r.program, r.root, "tag", "list", "-T", `name ++ "\n"`)
	if err != nil {
		return nil, fmt.Errorf("list jj tags: %w", err)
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
	args := []string{"diff", "--from", baseRev, "--to", targetRev, "--name-only"}
	if clean := vcs.CleanRelDir(dir); clean != "" {
		args = append(args, clean)
	}
	out, err := runJJ(ctx, r.program, r.root, args...)
	if err != nil {
		return nil, fmt.Errorf("jj diff %s..%s: %w", baseRev, targetRev, err)
	}
	var files []string
	for line := range strings.Lines(out) {
		if p := filepath.ToSlash(strings.TrimSpace(line)); p != "" {
			files = append(files, p)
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
	data, err := runJJBytes(ctx, r.program, r.root, "file", "show", "-r", rev, p)
	if err != nil {
		return nil, fmt.Errorf("jj file show %s@%s: %w", p, rev, err)
	}
	return data, nil
}

// Export extracts the tracked tree at rev into destDir using a single
// "git archive" invocation against the underlying Git store.
func (r *Repo) Export(ctx context.Context, rev, destDir string) error {
	if r.gitDir == "" {
		return fmt.Errorf("jj export %s: underlying git store not found", rev)
	}
	resolved, err := r.ResolveRev(ctx, rev)
	if err != nil {
		return err
	}
	// Prevent Git on Windows from rewriting LF to CRLF when archiving.
	// See https://cs.opensource.google/go/x/mod/+/refs/tags/v0.42.0:zip/zip.go;l=660.
	cmd := exec.CommandContext(ctx, r.gitProgram,
		"-c", "core.autocrlf=input",
		"-c", "core.eol=lf",
		"--git-dir", r.gitDir, "archive", "--format=tar", resolved.ID,
	)
	cmd.Dir = r.root
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("jj git archive %s pipe: %w", rev, err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start jj git archive %s: %w", rev, err)
	}
	extractErr := vcs.ExtractTar(stdout, destDir, "")
	waitErr := cmd.Wait()
	if waitErr != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			waitErr = fmt.Errorf("%w: %s", waitErr, msg)
		}
	}
	if err := errors.Join(extractErr, waitErr); err != nil {
		return fmt.Errorf("jj git archive %s: %w", rev, err)
	}
	return nil
}

// Begin creates an isolated temporary Jujutsu workspace rooted at rev.ID.
func (r *Repo) Begin(ctx context.Context, rev vcs.Revision) (_ vcs.Session, retErr error) {
	tmpDir, err := os.MkdirTemp("", "goship-jj-ws-*")
	if err != nil {
		return nil, fmt.Errorf("create temp jj workspace dir: %w", err)
	}
	wsName := filepath.Base(tmpDir)
	wsAdded := false
	defer func() {
		if retErr == nil {
			return
		}
		var vcsErr error
		if wsAdded {
			_, vcsErr = runJJ(context.Background(), r.program, r.root, "workspace", "forget", wsName)
		}
		retErr = errors.Join(retErr, vcsErr, os.RemoveAll(tmpDir))
	}()
	_, err = runJJ(ctx, r.program, r.root,
		"workspace", "add", "--name", wsName, "--revision", rev.ID, tmpDir,
	)
	if err != nil {
		return nil, fmt.Errorf("jj workspace add: %w", err)
	}
	wsAdded = true
	root, err := os.OpenRoot(tmpDir)
	if err != nil {
		return nil, fmt.Errorf("open jj workspace root: %w", err)
	}
	return &session{
		repo:   r,
		dir:    tmpDir,
		root:   root,
		wsName: wsName,
		rev:    rev,
		head:   rev.ID,
	}, nil
}

// Push pushes the bookmark via jj git push and tags via git push.
func (r *Repo) Push(ctx context.Context, remote, ref string, tags []string) error {
	args := []string{"git", "push"}
	if remote != "" {
		args = append(args, "--remote", remote)
	}
	if ref != "" {
		args = append(args, "--bookmark", ref)
	}
	if ref != "" {
		if _, err := runJJ(ctx, r.program, r.root, args...); err != nil {
			return fmt.Errorf("jj git push: %w", err)
		}
	}
	if len(tags) > 0 {
		if r.gitDir == "" {
			return fmt.Errorf("jj push tags: underlying git store not found")
		}
		if remote == "" {
			remote = "origin"
		}
		gitArgs := []string{"--git-dir", r.gitDir, "push", remote}
		for _, t := range tags {
			gitArgs = append(gitArgs, "refs/tags/"+t)
		}
		if _, err := runGitBytes(ctx, r.gitProgram, r.root, nil, gitArgs...); err != nil {
			return fmt.Errorf("push tags via git store: %w", err)
		}
	}
	return nil
}

// PushHint formats a jj git push command hint.
func (r *Repo) PushHint(remote string, res vcs.PublishResult) string {
	args := []string{"jj", "git", "push"}
	if remote != "" {
		args = append(args, "--remote", remote)
	}
	if res.Label != "" {
		args = append(args, "--bookmark", res.Label)
	}
	return strings.Join(args, " ")
}

func listFiles(ctx context.Context, program, dir, rev, subDir string) ([]vcs.FileEntry, error) {
	args := []string{"file", "list", "-r", rev}
	if clean := vcs.CleanRelDir(subDir); clean != "" {
		args = append(args, clean)
	}
	out, err := runJJ(ctx, program, dir, args...)
	if err != nil {
		return nil, fmt.Errorf("jj file list -r %s: %w", rev, err)
	}
	var entries []vcs.FileEntry
	for line := range strings.Lines(out) {
		if p := filepath.ToSlash(strings.TrimSpace(line)); p != "" {
			entries = append(entries, vcs.FileEntry{
				Path: p,
				Mode: vcs.FilePerm,
			})
		}
	}
	return entries, nil
}

func runJJ(ctx context.Context, program, dir string, args ...string) (string, error) {
	out, err := runJJBytes(ctx, program, dir, args...)
	return string(out), err
}

func runJJBytes(ctx context.Context, program, dir string, args ...string) ([]byte, error) {
	return vcs.RunCmd(ctx, dir, nil, nil, program, args...)
}

func runGitBytes(ctx context.Context, program, dir string, stdin []byte, args ...string) ([]byte, error) {
	return vcs.RunCmd(ctx, dir, stdin, nil, program, args...)
}
