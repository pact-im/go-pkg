package ui

import (
	"cmp"
	"fmt"
	"strings"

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
	multiRepo := len(ins.Repos) > 1
	_, _ = fmt.Fprintf(r.out, "%s %s\n\n",
		r.styles.title.Render("Modules"),
		r.styles.subtle.Render("("+formatReposSummary(ins.Repos)+")"),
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
			if multiRepo {
				rows = append(rows, []string{
					fmt.Sprintf("L%d", m.Layer),
					m.Repo,
					m.Path,
					m.Dir,
					latest,
					status,
				})
			} else {
				rows = append(rows, []string{
					fmt.Sprintf("L%d", m.Layer),
					m.Path,
					m.Dir,
					latest,
					status,
				})
			}
		}
	}

	headers := []string{"LAYER", "MODULE", "DIR", "LATEST", "STATUS"}
	if multiRepo {
		headers = []string{"LAYER", "REPO", "MODULE", "DIR", "LATEST", "STATUS"}
	}

	tbl := table.New().
		Border(lipgloss.RoundedBorder()).
		BorderStyle(r.styles.border).
		Headers(headers...).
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
		prefix := "- "
		if s.Repo != "" {
			prefix = "- [" + s.Repo + "] "
		}
		_, _ = fmt.Fprintf(r.out, "  %s %s\n",
			r.styles.subtle.Render(prefix+s.Path),
			r.styles.subtle.Render("("+s.Reason.String()+")"),
		)
	}
}

func formatRepoInfo(ri release.RepoInfo) string {
	revLabel := shortID(ri.Revision.ID)
	if ri.Revision.Label != "" {
		revLabel = ri.Revision.Label + " @ " + revLabel
	}
	if ri.Name != "" {
		return fmt.Sprintf("%s: %s, %s, %s", ri.Name, ri.VCS, ri.Workspace, revLabel)
	}
	return fmt.Sprintf("%s, %s, %s", ri.VCS, ri.Workspace, revLabel)
}

func formatReposSummary(repos []release.RepoInfo) string {
	if len(repos) == 1 {
		return formatRepoInfo(repos[0])
	}
	parts := make([]string, len(repos))
	for i, ri := range repos {
		parts[i] = formatRepoInfo(ri)
	}
	return strings.Join(parts, "; ")
}
