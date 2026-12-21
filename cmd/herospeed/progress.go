package main

import (
	"fmt"
	"io"

	"github.com/TechnoRed2026/herospeed/internal/ookla"
)

// liveLine rewrites one status line on stderr while a test runs.
type liveLine struct {
	w     io.Writer
	p     palette
	frame int
	shown bool
}

var spinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

func (l *liveLine) show(p ookla.Progress, unit string) {
	l.frame++
	spin := l.p.accent.Render(spinner[l.frame/2%len(spinner)])
	var text string
	switch p.Phase {
	case "directory", "select":
		text = fmt.Sprintf("%s %s", pad("finding server", 15), l.p.dim.Render(p.Note))
	case "ping":
		text = fmt.Sprintf("%s %s", pad("latency", 15), l.p.dim.Render(p.Note))
	case "download", "upload":
		st := l.p.down
		arrow, name := "↓", "download"
		if p.Phase == "upload" {
			st, arrow, name = l.p.up, "↑", "upload"
		}
		text = fmt.Sprintf("%s %s %s %s", st.Render(arrow+" "+pad(name, 12)), st.Render(meter(p.Fraction, 20, false)),
			st.Bold(true).Render(rpad(speed(p.Mbps, unit), 12)), l.p.dim.Render(fmt.Sprintf("%3.0f%%", p.Fraction*100)))
	case "done":
		return
	}
	suffix := ""
	if p.Server != nil && p.Phase != "ping" {
		suffix = "  " + l.p.dim.Render(trunc(p.Server.Label(), 40)+" · "+p.Protocol)
	}
	fmt.Fprintf(l.w, "\r\x1b[K %s %s%s", spin, text, suffix)
	l.shown = true
}

func (l *liveLine) clear() {
	if l.shown {
		fmt.Fprint(l.w, "\r\x1b[K")
	}
}
