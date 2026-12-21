package ui

import (
	"fmt"
	"strings"

	"go.pact.im/x/goupdate/internal/apidiff"
	"go.pact.im/x/goupdate/internal/planner"
	"go.pact.im/x/goupdate/internal/policy"
	"go.pact.im/x/goupdate/internal/syncer"
	"go.pact.im/x/goupdate/internal/testrun"
)

// RenderReport writes rep in the requested format.
func (r *Renderer) RenderReport(rep *Report, format Format) error {
	switch format {
	case FormatJSON:
		return writeJSON(r.raw, rep)
	case FormatHTML:
		return renderHTML(r.raw, rep)
	case FormatText:
		return r.renderReportText(rep)
	default:
		return &InvalidFormatError{
			Value:   string(format),
			Allowed: []Format{FormatText, FormatJSON, FormatHTML},
		}
	}
}

// RenderSync writes rep in the requested format.
func (r *Renderer) RenderSync(rep *SyncReport, format Format) error {
	switch format {
	case FormatJSON:
		return writeJSON(r.raw, rep)
	case FormatText:
		return r.renderSyncText(rep)
	default:
		return &InvalidFormatError{
			Value:   string(format),
			Allowed: []Format{FormatText, FormatJSON},
		}
	}
}

// RenderOscillation renders an OscillationError with exact per-module diffs.
func (r *Renderer) RenderOscillation(osc *syncer.OscillationError) error {
	if _, err := fmt.Fprintf(
		r.out,
		"%s %s\n",
		r.styles.err.Render("oscillation:"),
		osc.Error(),
	); err != nil {
		return err
	}
	for _, m := range osc.Modules {
		if _, err := fmt.Fprintf(r.out, "  %s\n", r.styles.module.Render(m.RelDir)); err != nil {
			return err
		}
		if err := r.renderDiffLines("go.mod", m.GoModDiff); err != nil {
			return err
		}
		if err := r.renderDiffLines("go.sum", m.GoSumDiff); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) renderDiffLines(file string, lines []syncer.DiffLine) error {
	if len(lines) == 0 {
		return nil
	}
	if _, err := fmt.Fprintf(r.out, "    %s %s\n", r.styles.subtle.Render(file), r.styles.subtle.Render("(sync vs tidy)")); err != nil {
		return err
	}
	for _, l := range lines {
		styled := string(l.Kind) + " " + l.Text
		switch l.Kind {
		case syncer.DiffAdded:
			styled = r.styles.added.Render(styled)
		case syncer.DiffRemoved:
			styled = r.styles.removed.Render(styled)
		}
		if _, err := fmt.Fprintf(r.out, "      %s\n", styled); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) renderSyncText(rep *SyncReport) error {
	status := r.styles.ok.Render("synced")
	if rep.Check {
		if rep.Clean {
			status = r.styles.ok.Render("clean")
		} else {
			status = r.styles.warn.Render("out of sync")
		}
	} else if rep.Clean {
		status = r.styles.ok.Render("already in sync")
	}

	if _, err := fmt.Fprintf(
		r.out,
		"%s %s (%d round(s), %d tidy run(s))\n",
		r.styles.title.Render("sync:"),
		status,
		rep.Rounds,
		rep.TidiedModules,
	); err != nil {
		return err
	}
	if len(rep.Files) > 0 {
		label := "Modified files"
		if rep.Check {
			label = "Files needing sync"
		}
		if _, err := fmt.Fprintf(r.out, "\n%s\n", r.styles.title.Render(label)); err != nil {
			return err
		}
		for _, f := range rep.Files {
			if _, err := fmt.Fprintf(r.out, "  %s\n", f); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Renderer) renderReportText(rep *Report) error {
	if rep == nil || rep.Plan == nil {
		return nil
	}
	p := rep.Plan
	header := "Plan"
	if rep.Applied {
		header = "Updated"
	}

	if _, err := fmt.Fprintf(
		r.out,
		"%s %s %s\n",
		r.styles.title.Render(header),
		r.styles.subtle.Render("["+p.Workspace.String()+"]"),
		r.formatSummaryCounts(p),
	); err != nil {
		return err
	}

	if p.GoVersion != "" {
		if _, err := fmt.Fprintf(r.out, "  go directive: %s\n", r.styles.version.Render(p.GoVersion)); err != nil {
			return err
		}
	}

	if err := r.renderUpdatedText(p.Updated, p.APIDiff); err != nil {
		return err
	}
	if err := r.renderModuleRefsText("Added", "+", p.Added, r.styles.added); err != nil {
		return err
	}
	if err := r.renderModuleRefsText("Removed", "-", p.Removed, r.styles.removed); err != nil {
		return err
	}
	if err := r.renderHeldText(p.Held); err != nil {
		return err
	}
	if p.APIDiff != nil {
		if err := r.renderCompileErrorsText(p.APIDiff.CompileErrors); err != nil {
			return err
		}
	}
	if err := r.renderWarningsText(p.Warnings); err != nil {
		return err
	}
	if err := r.renderFilesText(p.FilePaths, rep.Applied); err != nil {
		return err
	}
	if rep.Tests != nil {
		if err := r.renderTestsText(rep.Tests); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) formatSummaryCounts(p *planner.Plan) string {
	parts := []string{
		fmt.Sprintf("%d updated", len(p.Updated)),
	}
	if len(p.Added) > 0 {
		parts = append(parts, fmt.Sprintf("%d added", len(p.Added)))
	}
	if len(p.Removed) > 0 {
		parts = append(parts, fmt.Sprintf("%d removed", len(p.Removed)))
	}
	if len(p.Held) > 0 {
		parts = append(parts, fmt.Sprintf("%d held", len(p.Held)))
	}
	if len(p.FilePaths) > 0 {
		parts = append(parts, fmt.Sprintf("%d file(s)", len(p.FilePaths)))
	}
	return r.styles.subtle.Render("(" + strings.Join(parts, ", ") + ")")
}

func (r *Renderer) renderUpdatedText(updated []planner.ModuleChange, diffRes *apidiff.Result) error {
	if len(updated) == 0 {
		return nil
	}
	if _, err := fmt.Fprintf(r.out, "\n%s\n", r.styles.title.Render("Updated dependencies")); err != nil {
		return err
	}
	for _, u := range updated {
		if _, err := fmt.Fprintf(
			r.out,
			"  %s %s %s %s\n",
			r.styles.module.Render(u.Path),
			r.styles.subtle.Render(u.OldVersion),
			r.styles.subtle.Render("=>"),
			r.styles.version.Render(u.NewVersion),
		); err != nil {
			return err
		}
		if u.Deprecated != "" {
			if _, err := fmt.Fprintf(r.out, "    %s %s\n", r.styles.warn.Render("deprecated:"), u.Deprecated); err != nil {
				return err
			}
		}
		if md, ok := diffRes.ModuleByPath(u.Path); ok && !md.Unchanged() {
			if err := r.renderModuleAPIDiffText(md); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Renderer) renderModuleAPIDiffText(md *apidiff.ModuleDiff) error {
	for _, pkg := range md.RemovedPackages {
		if _, err := fmt.Fprintf(r.out, "    %s %s\n", r.styles.removed.Render("- pkg"), pkg); err != nil {
			return err
		}
	}
	for _, pkg := range md.AddedPackages {
		if _, err := fmt.Fprintf(r.out, "    %s %s\n", r.styles.added.Render("+ pkg"), pkg); err != nil {
			return err
		}
	}
	for _, pd := range md.ChangedPackages {
		if _, err := fmt.Fprintf(r.out, "    %s\n", r.styles.subtle.Render(pd.Path)); err != nil {
			return err
		}
		for _, msg := range pd.Incompatible {
			if _, err := fmt.Fprintf(r.out, "      %s %s\n", r.styles.err.Render("incompatible:"), msg); err != nil {
				return err
			}
		}
		for _, msg := range pd.Compatible {
			if _, err := fmt.Fprintf(r.out, "      %s %s\n", r.styles.ok.Render("compatible:"), msg); err != nil {
				return err
			}
		}
	}
	for _, b := range md.OldBroken {
		if _, err := fmt.Fprintf(r.out, "    %s %s: %s\n", r.styles.warn.Render("old error:"), b.Path, strings.Join(b.Errors, "; ")); err != nil {
			return err
		}
	}
	for _, b := range md.NewBroken {
		if _, err := fmt.Fprintf(r.out, "    %s %s: %s\n", r.styles.err.Render("new error:"), b.Path, strings.Join(b.Errors, "; ")); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) renderModuleRefsText(title, sign string, refs []planner.ModuleRef, style interface{ Render(...string) string }) error {
	if len(refs) == 0 {
		return nil
	}
	if _, err := fmt.Fprintf(r.out, "\n%s\n", r.styles.title.Render(title+" dependencies")); err != nil {
		return err
	}
	for _, ref := range refs {
		if _, err := fmt.Fprintf(r.out, "  %s %s@%s\n", style.Render(sign), ref.Path, ref.Version); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) renderHeldText(held []policy.HoldRecord) error {
	if len(held) == 0 {
		return nil
	}
	if _, err := fmt.Fprintf(r.out, "\n%s\n", r.styles.title.Render("Held / skipped dependencies")); err != nil {
		return err
	}
	for _, h := range held {
		verInfo := h.CurrentVersion
		if h.TargetVersion != "" {
			if verInfo != "" {
				verInfo = verInfo + " => " + h.TargetVersion
			} else {
				verInfo = h.TargetVersion
			}
		}
		if verInfo != "" {
			if _, err := fmt.Fprintf(
				r.out,
				"  %s %s %s\n",
				r.styles.held.Render(h.Path),
				r.styles.subtle.Render(verInfo),
				r.styles.warn.Render("("+h.Reason.String()+")"),
			); err != nil {
				return err
			}
		} else {
			if _, err := fmt.Fprintf(
				r.out,
				"  %s %s\n",
				r.styles.held.Render(h.Path),
				r.styles.warn.Render("("+h.Reason.String()+")"),
			); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Renderer) renderCompileErrorsText(errs []apidiff.CompileError) error {
	if len(errs) == 0 {
		return nil
	}
	if _, err := fmt.Fprintf(r.out, "\n%s\n", r.styles.err.Render("Workspace compile errors")); err != nil {
		return err
	}
	for _, ce := range errs {
		if _, err := fmt.Fprintf(r.out, "  %s\n", r.styles.module.Render(ce.Package)); err != nil {
			return err
		}
		for _, msg := range ce.Errors {
			if _, err := fmt.Fprintf(r.out, "    %s\n", msg); err != nil {
				return err
			}
		}
		if len(ce.SuspectDeps) > 0 {
			if _, err := fmt.Fprintf(r.out, "    %s %s\n", r.styles.subtle.Render("suspects:"), strings.Join(ce.SuspectDeps, ", ")); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Renderer) renderWarningsText(warnings []planner.Warning) error {
	if len(warnings) == 0 {
		return nil
	}
	if _, err := fmt.Fprintf(r.out, "\n%s\n", r.styles.warn.Render("Warnings")); err != nil {
		return err
	}
	for _, w := range warnings {
		if w.Module != "" {
			if _, err := fmt.Fprintf(r.out, "  %s: %s\n", w.Module, w.String()); err != nil {
				return err
			}
		} else {
			if _, err := fmt.Fprintf(r.out, "  %s\n", w.String()); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Renderer) renderFilesText(files []string, applied bool) error {
	if len(files) == 0 {
		return nil
	}
	title := "Planned file changes"
	if applied {
		title = "Modified files"
	}
	if _, err := fmt.Fprintf(r.out, "\n%s\n", r.styles.title.Render(title)); err != nil {
		return err
	}
	for _, f := range files {
		if _, err := fmt.Fprintf(r.out, "  %s\n", f); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) renderTestsText(t *testrun.Report) error {
	status := r.styles.ok.Render("passed")
	if t.Failed {
		status = r.styles.err.Render("failed")
	} else if t.DecodeError != "" {
		status = r.styles.warn.Render("passed (malformed output)")
	}
	if _, err := fmt.Fprintf(
		r.out,
		"\n%s %s (%d passed, %d failed, %d skipped)\n",
		r.styles.title.Render("Tests"),
		status,
		t.PassedPackages,
		len(t.FailedPackages),
		t.SkippedCount,
	); err != nil {
		return err
	}
	for _, ev := range t.Events {
		if ev.Output == nil {
			continue
		}
		out := *ev.Output
		if !t.Failed && !strings.HasPrefix(out, "ok  \t") && !strings.HasPrefix(out, "?   \t") {
			continue
		}
		if _, err := r.out.WriteString("  " + out); err != nil {
			return err
		}
	}
	if t.DecodeError != "" {
		if _, err := fmt.Fprintf(r.out, "  %s %s\n", r.styles.err.Render("decode error:"), t.DecodeError); err != nil {
			return err
		}
	}
	if t.Stderr != "" {
		if _, err := fmt.Fprintf(r.out, "  %s\n%s\n", r.styles.subtle.Render("stderr:"), strings.TrimRight(t.Stderr, "\n")); err != nil {
			return err
		}
	}
	return nil
}
