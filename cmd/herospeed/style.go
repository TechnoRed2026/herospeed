package main

import (
	"io"

	"github.com/charmbracelet/lipgloss"
)

// palette is the shared colour set; render adapts it to the terminal.
type palette struct {
	r                                    *lipgloss.Renderer
	down, up, accent, dim, ok, warn, bad lipgloss.Style
	bold, brand                          lipgloss.Style
}

func newPalette(w io.Writer) palette {
	r := lipgloss.NewRenderer(w)
	c := func(dark, light string) lipgloss.Style {
		return r.NewStyle().Foreground(lipgloss.AdaptiveColor{Dark: dark, Light: light})
	}
	return palette{
		r:      r,
		down:   c("#22d3ee", "#0891b2"),
		up:     c("#f472b6", "#be185d"),
		accent: c("#a78bfa", "#6d28d9"),
		dim:    c("#8b8fa3", "#6b6f85"),
		ok:     c("#4ade80", "#15803d"),
		warn:   c("#fbbf24", "#b45309"),
		bad:    c("#f87171", "#b91c1c"),
		bold:   r.NewStyle().Bold(true),
		brand:  c("#e879f9", "#a21caf").Bold(true),
	}
}
