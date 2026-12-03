package ui

import (
	"cmp"
	"fmt"
	"strings"

	"charm.land/lipgloss/v2/tree"

	"go.pact.im/x/goship/internal/release"
)

// RenderPlan renders a release plan in FormatText or FormatJSON.
func (r *Renderer) RenderPlan(plan *release.Plan, format Format) error {
	switch format {
	case "", FormatText:
		return r.renderPlanText(plan)
	case FormatJSON:
		return writeJSON(r.out, plan)
	default:
		return fmt.Errorf("unsupported plan format %q (expected text or json)", format)
	}
}

func (r *Renderer) renderPlanText(plan *release.Plan) error {
	revLabel := shortID(plan.Revision.ID)
	if plan.Revision.Label != "" {
		revLabel = plan.Revision.Label + " @ " + revLabel
	}

	header := fmt.Sprintf("Release Plan: %d modules, %d layers, %d commits, %d tags",
		plan.TotalModules, len(plan.Layers), plan.TotalCommits, plan.TotalTags)
	root := tree.Root(
		r.styles.title.Render(header) + " " +
			r.styles.subtle.Render(fmt.Sprintf("[%s / %s]", plan.VCS, revLabel)),
	).EnumeratorStyle(r.styles.border)

	for _, layer := range plan.Layers {
		layerTitle := fmt.Sprintf("Layer %d (%d modules)", layer.Index, len(layer.Modules))
		layerNode := tree.Root(r.styles.layer.Render(layerTitle))
		if layer.CommitMessage != "" {
			subject, _, _ := strings.Cut(layer.CommitMessage, "\n")
			layerNode.Child(r.styles.commit.Render("commit: ") + subject)
		}
		for _, m := range layer.Modules {
			prev := cmp.Or(m.PreviousVersion, "(none)")
			line := fmt.Sprintf("%s  %s -> %s  %s",
				r.styles.module.Render(m.Path),
				r.styles.subtle.Render(prev),
				r.styles.version.Render(m.TargetVersion),
				r.styles.tag.Render("["+m.Tag+"]"),
			)
			if len(m.Deps) > 0 {
				modNode := tree.Root(line)
				modNode.Child(r.styles.subtle.Render("bumps: " + strings.Join(m.Deps, ", ")))
				layerNode.Child(modNode)
			} else {
				layerNode.Child(line)
			}
		}
		root.Child(layerNode)
	}

	_, _ = fmt.Fprintln(r.out, root.String())
	if len(plan.Warnings) > 0 {
		_, _ = fmt.Fprintf(r.out, "\n%s\n", r.styles.warn.Render(fmt.Sprintf("Warnings (%d):", len(plan.Warnings))))
		for _, w := range plan.Warnings {
			_, _ = fmt.Fprintf(r.out, "  %s\n", r.styles.warn.Render("! "+w))
		}
	}
	r.renderSkipped(plan.Skipped)
	return nil
}

// RenderStep prints a single live progress event during execution.
func (r *Renderer) RenderStep(ev release.StepEvent) {
	switch ev.Kind {
	case release.StepCommit:
		subject, _, _ := strings.Cut(ev.Message, "\n")
		_, _ = fmt.Fprintf(r.out, "  %s %s %s\n",
			r.styles.commit.Render("commit"),
			r.styles.subtle.Render(shortID(ev.Commit)),
			subject,
		)
	case release.StepTag:
		_, _ = fmt.Fprintf(r.out, "  %s    %s %s\n",
			r.styles.tag.Render("tag"),
			r.styles.tag.Render(ev.Tag),
			r.styles.subtle.Render("("+ev.Module+")"),
		)
	case release.StepPush:
		_, _ = fmt.Fprintf(r.out, "  %s   %s\n",
			r.styles.ok.Render("push"),
			ev.Message,
		)
	}
}

// RenderResult renders the final execution summary in FormatText or FormatJSON.
func (r *Renderer) RenderResult(plan *release.Plan, res *release.Result, format Format) error {
	switch format {
	case "", FormatText:
		return r.renderResultText(plan, res)
	case FormatJSON:
		return writeJSON(r.out, struct {
			Plan   *release.Plan   `json:"plan"`
			Result *release.Result `json:"result"`
		}{Plan: plan, Result: res})
	default:
		return fmt.Errorf("unsupported output format %q (expected text or json)", format)
	}
}

func (r *Renderer) renderResultText(plan *release.Plan, res *release.Result) error {
	_, _ = fmt.Fprintf(r.out, "\n%s %d modules tagged across %d layers (%d commits).\n",
		r.styles.ok.Render("Release complete:"),
		plan.TotalModules,
		len(plan.Layers),
		len(res.Commits),
	)
	if res.Pushed {
		msg := "Pushed to remote."
		if res.Remote != "" {
			msg = "Pushed to " + res.Remote + "."
		}
		_, _ = fmt.Fprintf(r.out, "%s\n", r.styles.subtle.Render(msg))
		return nil
	}

	if res.Publish.PushHint != "" {
		_, _ = fmt.Fprintf(r.out, "%s\n  %s\n",
			r.styles.subtle.Render("Nothing was pushed. To publish:"),
			res.Publish.PushHint,
		)
	}
	return nil
}
