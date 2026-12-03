package ui

import (
	"cmp"
	"fmt"

	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"

	"go.pact.im/x/goship/internal/release"
)

// RenderList renders module inspection output in FormatText or FormatJSON.
func (r *Renderer) RenderList(ins *release.Inspection, format Format) error {
	switch format {
	case "", FormatText:
		return r.renderListText(ins)
	case FormatJSON:
		return writeJSON(r.out, ins)
	default:
		return fmt.Errorf("unsupported list format %q (expected text or json)", format)
	}
}

func (r *Renderer) renderListText(ins *release.Inspection) error {
	revLabel := shortID(ins.Revision.ID)
	if ins.Revision.Label != "" {
		revLabel = ins.Revision.Label + " @ " + revLabel
	}
	_, _ = fmt.Fprintf(r.out, "%s %s\n\n",
		r.styles.title.Render("Modules"),
		r.styles.subtle.Render(fmt.Sprintf("(%s, %s, %s)", ins.VCS, ins.Discovery, revLabel)),
	)

	var rows [][]string
	for _, layer := range ins.Layers {
		for _, m := range layer {
			latest := cmp.Or(m.LatestVer, "-")
			status := r.styles.subtle.Render("clean")
			switch {
			case m.LatestTag == "":
				status = r.styles.warn.Render("unreleased")
			case m.Changed:
				status = r.styles.ok.Render(fmt.Sprintf("changed (%d)", m.ChangedFiles))
			}
			rows = append(rows, []string{
				fmt.Sprintf("L%d", m.Layer),
				m.Path,
				m.Dir,
				latest,
				status,
			})
		}
	}

	tbl := table.New().
		Border(lipgloss.RoundedBorder()).
		BorderStyle(r.styles.border).
		Headers("LAYER", "MODULE", "DIR", "LATEST", "STATUS").
		Rows(rows...).
		StyleFunc(func(row, _ int) lipgloss.Style {
			if row == table.HeaderRow {
				return r.styles.header
			}
			return lipgloss.NewStyle().Padding(0, 1)
		})

	_, _ = fmt.Fprintln(r.out, tbl.Render())
	r.renderSkipped(ins.Skipped)
	return nil
}

func (r *Renderer) renderSkipped(skipped []release.SkippedInfo) {
	if len(skipped) == 0 {
		return
	}
	label := fmt.Sprintf("Skipped (%d):", len(skipped))
	_, _ = fmt.Fprintf(r.out, "\n%s\n", r.styles.subtle.Render(label))
	for _, s := range skipped {
		_, _ = fmt.Fprintf(r.out, "  %s %s\n",
			r.styles.subtle.Render("- "+s.Path),
			r.styles.subtle.Render("("+s.Reason+")"),
		)
	}
}
