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
	multiRepo := len(plan.Repos) > 1
	header := fmt.Sprintf("Release Plan: %d modules, %d layers, %d commits, %d tags",
		plan.TotalModules, plan.TotalLayers, plan.TotalCommits, plan.TotalTags)
	root := tree.Root(
		r.styles.title.Render(header) + " " +
			r.styles.subtle.Render("["+formatReposSummary(plan.Repos)+"]"),
	).EnumeratorStyle(r.styles.border)

	// Group operations by layer index while preserving order.
	opsByLayer := make(map[int][]release.Op)
	maxLayer := plan.TotalLayers - 1
	for _, op := range plan.Ops {
		opsByLayer[op.Layer] = append(opsByLayer[op.Layer], op)
		if op.Layer > maxLayer {
			maxLayer = op.Layer
		}
	}

	for layerIdx := 0; layerIdx <= maxLayer; layerIdx++ {
		ops := opsByLayer[layerIdx]
		if len(ops) == 0 {
			continue
		}

		isConsumerLayer := layerIdx >= plan.TotalLayers
		var layerTitle string
		if isConsumerLayer {
			layerTitle = "Consumer Updates"
		} else {
			tagCount := 0
			for _, op := range ops {
				if op.Kind == release.OpTag {
					tagCount++
				}
			}
			layerTitle = fmt.Sprintf("Layer %d (%d modules)", layerIdx, tagCount)
		}
		layerNode := tree.Root(r.styles.layer.Render(layerTitle))

		for _, op := range ops {
			repoBadge := ""
			if multiRepo && op.Repo != "" {
				repoBadge = r.styles.subtle.Render("[" + op.Repo + "] ")
			}
			switch op.Kind {
			case release.OpCommit:
				subject, _, _ := strings.Cut(op.Message, "\n")
				commitLabel := repoBadge + r.styles.commit.Render("commit: ") + subject
				if isConsumerLayer {
					commitNode := tree.Root(commitLabel)
					for _, u := range op.Updates {
						commitNode.Child(fmt.Sprintf("%s  %s",
							r.styles.module.Render(u.Path),
							r.styles.subtle.Render("bumps: "+strings.Join(u.Deps, ", ")),
						))
					}
					layerNode.Child(commitNode)
				} else {
					layerNode.Child(commitLabel)
				}

			case release.OpTag:
				m := op.Module
				prev := cmp.Or(m.PreviousVersion, "(none)")
				line := fmt.Sprintf("%s%s  %s -> %s  %s",
					repoBadge,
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
	prefix := "  "
	if ev.Repo != "" {
		prefix = "  " + r.styles.subtle.Render("["+ev.Repo+"]") + " "
	}
	switch ev.Kind {
	case release.StepCommit:
		subject, _, _ := strings.Cut(ev.Message, "\n")
		_, _ = fmt.Fprintf(r.out, "%s%s %s %s\n",
			prefix,
			r.styles.commit.Render("commit"),
			r.styles.subtle.Render(shortID(ev.Commit)),
			subject,
		)
	case release.StepTag:
		_, _ = fmt.Fprintf(r.out, "%s%s    %s %s\n",
			prefix,
			r.styles.tag.Render("tag"),
			r.styles.tag.Render(ev.Tag),
			r.styles.subtle.Render("("+ev.Module+")"),
		)
	case release.StepPush:
		_, _ = fmt.Fprintf(r.out, "%s%s   %s\n",
			prefix,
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
	totalCommits := 0
	allPushed := len(res.Repos) > 0
	for _, rr := range res.Repos {
		totalCommits += len(rr.Commits)
		if !rr.Pushed {
			allPushed = false
		}
	}

	_, _ = fmt.Fprintf(r.out, "\n%s %d modules tagged across %d layers (%d commits).\n",
		r.styles.ok.Render("Release complete:"),
		plan.TotalModules,
		plan.TotalLayers,
		totalCommits,
	)
	if allPushed {
		_, _ = fmt.Fprintln(r.out, r.styles.ok.Render("Pushed refs and tags to remote."))
		return nil
	}
	for _, rr := range res.Repos {
		if rr.Pushed || rr.Publish.PushHint == "" {
			continue
		}
		if len(res.Repos) > 1 && rr.Repo != "" {
			_, _ = fmt.Fprintf(r.out, "Next (%s): %s\n", rr.Repo, rr.Publish.PushHint)
		} else {
			_, _ = fmt.Fprintf(r.out, "Next: %s\n", rr.Publish.PushHint)
		}
	}
	return nil
}
