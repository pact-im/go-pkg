package ui

import (
	"fmt"
	"io"

	"charm.land/lipgloss/v2/tree"

	"go.pact.im/x/goship/internal/release"
)

// RenderGraph renders the layered module dependency graph in FormatText,
// FormatJSON, FormatDOT, or FormatMermaid.
func (r *Renderer) RenderGraph(ins *release.Inspection, format Format) error {
	switch format {
	case "", FormatText:
		return r.renderGraphText(ins)
	case FormatJSON:
		return writeJSON(r.out, ins)
	case FormatDOT:
		return renderGraphDOT(r.out, ins)
	case FormatMermaid:
		return renderGraphMermaid(r.out, ins)
	default:
		return fmt.Errorf("unsupported graph format %q (expected text, json, dot, or mermaid)", format)
	}
}

func (r *Renderer) renderGraphText(ins *release.Inspection) error {
	title := fmt.Sprintf("Module Dependency Graph (%d layers)", len(ins.Layers))
	root := tree.Root(r.styles.title.Render(title)).
		EnumeratorStyle(r.styles.border)

	multiRepo := len(ins.Repos) > 1
	for i, layer := range ins.Layers {
		layerTitle := fmt.Sprintf("Layer %d (%d modules)", i, len(layer))
		layerNode := tree.Root(r.styles.layer.Render(layerTitle))
		for _, m := range layer {
			loc := m.Dir
			if multiRepo && m.Repo != "" {
				loc = m.Repo + ":" + m.Dir
			}
			label := r.styles.module.Render(m.Path) + " " + r.styles.subtle.Render("("+loc+")")
			if len(m.Deps) == 0 {
				layerNode.Child(label)
				continue
			}
			modNode := tree.Root(label)
			for _, dep := range m.Deps {
				modNode.Child(r.styles.subtle.Render("depends on " + dep))
			}
			layerNode.Child(modNode)
		}
		root.Child(layerNode)
	}
	_, _ = fmt.Fprintln(r.out, root.String())
	return nil
}

func renderGraphDOT(w io.Writer, ins *release.Inspection) error {
	_, _ = fmt.Fprintln(w, "digraph goship {")
	_, _ = fmt.Fprintln(w, "  rankdir=BT;")
	for i, layer := range ins.Layers {
		_, _ = fmt.Fprintf(w, "  subgraph cluster_layer_%d {\n", i)
		_, _ = fmt.Fprintf(w, "    label=\"Layer %d\";\n", i)
		for _, m := range layer {
			_, _ = fmt.Fprintf(w, "    %q;\n", m.Path)
		}
		_, _ = fmt.Fprintln(w, "  }")
	}
	for _, layer := range ins.Layers {
		for _, m := range layer {
			for _, dep := range m.Deps {
				_, _ = fmt.Fprintf(w, "  %q -> %q;\n", m.Path, dep)
			}
		}
	}
	_, _ = fmt.Fprintln(w, "}")
	return nil
}

func renderGraphMermaid(w io.Writer, ins *release.Inspection) error {
	_, _ = fmt.Fprintln(w, "flowchart BT")
	ids := make(map[string]string)
	idx := 0
	for i, layer := range ins.Layers {
		_, _ = fmt.Fprintf(w, "  subgraph layer%d[\"Layer %d\"]\n", i, i)
		for _, m := range layer {
			id := fmt.Sprintf("m%d", idx)
			idx++
			ids[m.Path] = id
			_, _ = fmt.Fprintf(w, "    %s[%q]\n", id, m.Path)
		}
		_, _ = fmt.Fprintln(w, "  end")
	}
	for _, layer := range ins.Layers {
		for _, m := range layer {
			for _, dep := range m.Deps {
				_, _ = fmt.Fprintf(w, "  %s --> %s\n", ids[m.Path], ids[dep])
			}
		}
	}
	return nil
}
