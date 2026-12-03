package ui

import (
	"fmt"

	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/tree"

	"go.pact.im/x/goship/internal/release"
)

// RenderDiff renders per-module API diffs in FormatText or FormatJSON.
func (r *Renderer) RenderDiff(ins *release.Inspection, format Format) error {
	switch format {
	case "", FormatText:
		return r.renderDiffText(ins)
	case FormatJSON:
		return writeJSON(r.out, ins)
	default:
		return fmt.Errorf("unsupported diff format %q (expected text or json)", format)
	}
}

func (r *Renderer) renderDiffText(ins *release.Inspection) error {
	revLabel := shortID(ins.Revision.ID)
	if ins.Revision.Label != "" {
		revLabel = ins.Revision.Label + " @ " + revLabel
	}
	root := tree.Root(
		r.styles.title.Render("API Diff") + " " +
			r.styles.subtle.Render(fmt.Sprintf("(%s, %s)", ins.VCS, revLabel)),
	).EnumeratorStyle(r.styles.border)

	errStyle := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("9"))
	anyShown := false

	for _, layer := range ins.Layers {
		for _, m := range layer {
			if !m.Changed {
				continue
			}
			anyShown = true
			if m.LatestTag == "" {
				root.Child(r.styles.module.Render(m.Path) + " " + r.styles.warn.Render("(unreleased)"))
				continue
			}
			if m.APIDiff == nil || m.APIDiff.IsEmpty() {
				label := fmt.Sprintf("%s %s %s",
					r.styles.module.Render(m.Path),
					r.styles.subtle.Render("since "+m.LatestTag),
					r.styles.subtle.Render("(no exported API changes; suggested: patch)"),
				)
				root.Child(label)
				continue
			}

			header := fmt.Sprintf("%s %s %s",
				r.styles.module.Render(m.Path),
				r.styles.subtle.Render("since "+m.LatestTag),
				r.styles.version.Render(fmt.Sprintf("[suggested: %s]", m.SuggestedBump)),
			)
			modNode := tree.Root(header)
			for _, p := range m.APIDiff.RemovedPackages {
				modNode.Child(errStyle.Render("breaking: ") + "removed package " + p)
			}
			for _, p := range m.APIDiff.AddedPackages {
				modNode.Child(r.styles.ok.Render("compatible: ") + "added package " + p)
			}
			for _, pd := range m.APIDiff.Packages {
				pkgNode := tree.Root(r.styles.layer.Render(pd.Path))
				for _, msg := range pd.Incompatible {
					pkgNode.Child(errStyle.Render("breaking: ") + msg)
				}
				for _, msg := range pd.Compatible {
					pkgNode.Child(r.styles.ok.Render("compatible: ") + msg)
				}
				modNode.Child(pkgNode)
			}
			root.Child(modNode)
		}
	}

	if !anyShown {
		root.Child(r.styles.subtle.Render("no changed modules"))
	}

	_, _ = fmt.Fprintln(r.out, root.String())
	return nil
}
