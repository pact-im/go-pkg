package fossilvcs

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"go.pact.im/x/goship/internal/vcs"
)

// Name is the backend identifier for Fossil.
const Name = "fossil"

const defaultRev = "current"

// Config holds Fossil-specific options decoded from goship.json’s "vcs" object.
type Config struct {
	// Program overrides the fossil executable name or path passed to
	// exec.LookPath (default "fossil").
	Program string `json:"program,omitzero"`
	// RawTags passes --raw to "fossil tag add" instead of creating symbolic
	// (sym-*) tags.
	RawTags bool `json:"rawTags,omitzero"`
}

// Opener returns a vcs.Opener for the Fossil backend using cfg.
func Opener(cfg Config) vcs.Opener {
	return vcs.Opener{
		Name: Name,
		Open: func(ctx context.Context, dir string) (vcs.VCS, error) {
			return Open(ctx, dir, cfg)
		},
	}
}

// Repo implements vcs.VCS for a Fossil repository checkout.
type Repo struct {
	root    string
	repoDB  string
	program string
	cfg     Config
}

// Open locates the Fossil checkout containing dir.
func Open(ctx context.Context, dir string, cfg Config) (vcs.VCS, error) {
	prog, err := exec.LookPath(cmp.Or(cfg.Program, Name))
	if err != nil {
		return nil, fmt.Errorf("fossil binary not found: %w", err)
	}
	out, err := runFossil(ctx, prog, dir, "status")
	if err != nil {
		return nil, fmt.Errorf("not a fossil checkout: %w", err)
	}

	var root, repoDB string
	for line := range strings.SplitSeq(out, "\n") {
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		switch strings.TrimSpace(key) {
		case "local-root":
			root = filepath.Clean(val)
		case "repository":
			repoDB = filepath.Clean(val)
		}
	}
	if root == "" || repoDB == "" {
		return nil, fmt.Errorf("could not determine fossil root and repository from status")
	}
	return &Repo{
		root:    root,
		repoDB:  repoDB,
		program: prog,
		cfg:     cfg,
	}, nil
}

// Name returns "fossil".
func (r *Repo) Name() string { return Name }

// Root returns the absolute path to the checkout root.
func (r *Repo) Root() string { return r.root }

// ResolveRev resolves rev ("" defaults to "current").
func (r *Repo) ResolveRev(ctx context.Context, rev string) (vcs.Revision, error) {
	rev = cmp.Or(rev, defaultRev)
	out, err := runFossil(ctx, r.program, r.root, "timeline", "-n", "1", "-F", "%H|%b", rev)
	if err != nil {
		return vcs.Revision{}, fmt.Errorf("resolve fossil revision %q: %w", rev, err)
	}
	for line := range strings.Lines(out) {
		id, branch, ok := strings.Cut(strings.TrimSpace(line), "|")
		if ok && len(id) >= 10 {
			return vcs.Revision{
				ID:    strings.TrimSpace(id),
				Ref:   strings.TrimSpace(branch),
				Label: strings.TrimSpace(branch),
			}, nil
		}
	}
	return vcs.Revision{}, fmt.Errorf("resolve fossil revision %q: could not parse timeline output", rev)
}

// Tags returns all tags in the Fossil repository.
func (r *Repo) Tags(ctx context.Context) ([]string, error) {
	out, err := runFossil(ctx, r.program, r.root, "tag", "list")
	if err != nil {
		return nil, fmt.Errorf("list fossil tags: %w", err)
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
	out, err := runFossil(ctx, r.program, r.root, "diff", "--brief", "--from", baseRev, "--to", targetRev)
	if err != nil {
		return nil, fmt.Errorf("fossil diff %s..%s: %w", baseRev, targetRev, err)
	}
	prefix := vcs.DirPrefix(dir)
	var files []string
	for line := range strings.Lines(out) {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		p := filepath.ToSlash(fields[len(fields)-1])
		if prefix != "" && !strings.HasPrefix(p, prefix) {
			continue
		}
		files = append(files, p)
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
	data, err := runFossilBytes(ctx, r.program, r.root, "cat", "-r", rev, p)
	if err != nil {
		return nil, fmt.Errorf("fossil cat %s@%s: %w", p, rev, err)
	}
	return data, nil
}

// Export extracts the tracked tree at rev into destDir using a single
// "fossil tarball" invocation.
func (r *Repo) Export(ctx context.Context, rev, destDir string) error {
	const topDir = "goship-export"
	cmd := exec.CommandContext(ctx, r.program, "tarball", rev, "-", "--name", topDir)
	cmd.Dir = r.root
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("fossil tarball %s pipe: %w", rev, err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start fossil tarball %s: %w", rev, err)
	}
	gz, err := gzip.NewReader(stdout)
	if err != nil {
		_, _ = io.Copy(io.Discard, stdout)
		waitErr := cmd.Wait()
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			err = fmt.Errorf("%w: %s", err, msg)
		}
		return fmt.Errorf("decompress fossil tarball %s: %w", rev, errors.Join(err, waitErr))
	}
	extractErr := vcs.ExtractTar(gz, destDir, topDir+"/")
	closeErr := gz.Close()
	_, _ = io.Copy(io.Discard, stdout)
	waitErr := cmd.Wait()
	if waitErr != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			waitErr = fmt.Errorf("%w: %s", waitErr, msg)
		}
	}
	if err := errors.Join(extractErr, closeErr, waitErr); err != nil {
		return fmt.Errorf("fossil tarball %s: %w", rev, err)
	}
	return nil
}

// Begin opens an isolated temporary Fossil checkout at rev.ID.
func (r *Repo) Begin(ctx context.Context, rev vcs.Revision) (_ vcs.Session, retErr error) {
	tmpDir, err := os.MkdirTemp("", "goship-fossil-checkout-*")
	if err != nil {
		return nil, fmt.Errorf("create temp fossil checkout dir: %w", err)
	}
	opened := false
	defer func() {
		if retErr == nil {
			return
		}
		var vcsErr error
		if opened {
			_, vcsErr = runFossil(context.Background(), r.program, tmpDir, "close", "--force")
		}
		retErr = errors.Join(retErr, vcsErr, os.RemoveAll(tmpDir))
	}()
	if _, err := runFossil(ctx, r.program, tmpDir, "open", r.repoDB, rev.ID); err != nil {
		return nil, fmt.Errorf("fossil open %s: %w", rev.ID, err)
	}
	opened = true
	if user, err := runFossil(ctx, r.program, r.root, "user", "default"); err == nil {
		if u := strings.TrimSpace(user); u != "" {
			if _, err := runFossil(ctx, r.program, tmpDir, "user", "default", u); err != nil {
				return nil, fmt.Errorf("set fossil default user %q: %w", u, err)
			}
		}
	}
	root, err := os.OpenRoot(tmpDir)
	if err != nil {
		return nil, fmt.Errorf("open fossil checkout root: %w", err)
	}
	return &session{
		repo: r,
		dir:  tmpDir,
		root: root,
		rev:  rev,
		head: rev.ID,
	}, nil
}

// Push pushes commits and tags to remote (empty pushes to Fossil’s default URL).
func (r *Repo) Push(ctx context.Context, remote, _ string, _ []string) error {
	args := []string{"push"}
	if remote != "" {
		args = append(args, remote)
	}
	if _, err := runFossil(ctx, r.program, r.root, args...); err != nil {
		return fmt.Errorf("fossil push: %w", err)
	}
	return nil
}

// PushHint formats a fossil push command hint.
func (r *Repo) PushHint(remote string, _ vcs.PublishResult) string {
	if remote != "" {
		return "fossil push " + remote
	}
	return "fossil push"
}

func listFiles(ctx context.Context, program, dir, rev, subDir string) ([]vcs.FileEntry, error) {
	out, err := runFossil(ctx, program, dir, "ls", "-r", rev)
	if err != nil {
		return nil, fmt.Errorf("fossil ls -r %s: %w", rev, err)
	}
	prefix := vcs.DirPrefix(subDir)
	var entries []vcs.FileEntry
	for line := range strings.Lines(out) {
		p := filepath.ToSlash(strings.TrimSpace(line))
		if p == "" {
			continue
		}
		if prefix != "" && !strings.HasPrefix(p, prefix) {
			continue
		}
		entries = append(entries, vcs.FileEntry{
			Path: p,
			Mode: vcs.FilePerm,
		})
	}
	return entries, nil
}

func runFossil(ctx context.Context, program, dir string, args ...string) (string, error) {
	out, err := runFossilBytes(ctx, program, dir, args...)
	return string(out), err
}

func runFossilBytes(ctx context.Context, program, dir string, args ...string) ([]byte, error) {
	return vcs.RunCmd(ctx, dir, nil, nil, program, args...)
}
