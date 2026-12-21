package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/TechnoRed2026/herospeed/internal/ookla"
	"github.com/charmbracelet/lipgloss"
)

const listTop = 3

func topFor(cursor, vis int) int { return max(0, cursor-(max(vis, 1)-1)) }

func (m *model) listVis() int { return max(3, m.h-3-2) }

type hint struct{ key, label string }

func (m *model) View() string {
	if m.w < 46 || m.h < 14 {
		return "herospeed needs a terminal of at least 46x14 cells\n"
	}
	var body []string
	switch {
	case m.help:
		body = m.helpView()
	case m.page == pTest:
		body = m.testView()
	case m.page == pServers:
		body = m.serversView()
	case m.page == pProxy:
		body = m.proxyView()
	default:
		body = m.historyView()
	}
	avail := m.h - 3
	for len(body) < avail {
		body = append(body, "")
	}
	body = body[:avail]
	for i, l := range body {
		if vis(l) > m.w {
			body[i] = lipgloss.NewStyle().MaxWidth(m.w).Render(l)
		}
	}
	notice := ""
	if m.notice != "" {
		notice = "  " + m.t.warn.Render(trunc(m.notice, m.w-4))
	}
	out := append([]string{m.barLine()}, body...)
	out = append(out, notice, m.hintLine())
	return strings.Join(out, "\n")
}

func (m *model) barLine() string {
	t := &m.t
	var b strings.Builder
	sp := t.bar.Render(" ")
	b.WriteString(sp + lipgloss.NewStyle().Background(t.bar.GetBackground()).Inherit(t.brand).Render("HeroSpeed") + sp + sp)
	x := 12
	m.tabX = m.tabX[:0]
	full := 12
	for i, n := range pageNames {
		full += vis(fmt.Sprintf(" %d %s ", i+1, n))
		_ = i
	}
	compact := full > m.w
	for i, n := range pageNames {
		label := fmt.Sprintf(" %d %s ", i+1, n)
		if compact && page(i) != m.page {
			label = fmt.Sprintf(" %d ", i+1)
		}
		st := t.bar
		if page(i) == m.page && !m.help {
			st = t.pill
		}
		b.WriteString(st.Render(label))
		m.tabX = append(m.tabX, [2]int{x, x + vis(label)})
		x += vis(label)
	}
	desc := m.a.settings.Proxy.Describe("")
	if i := strings.Index(desc, " ("); i > 0 {
		desc = desc[:i]
	}
	unit := "Mbps"
	if m.unit() == "MBps" {
		unit = "MB/s"
	}
	right := fmt.Sprintf("via %s · %s · %s ", trunc(desc, 18), m.a.settings.Protocol, unit)
	gap := m.w - x - vis(right)
	if gap < 1 {
		right, gap = "", max(0, m.w-x)
	}
	b.WriteString(t.bar.Render(strings.Repeat(" ", gap) + right))
	return b.String()
}

func (m *model) hints() []hint {
	t := m.page
	switch {
	case m.help:
		return []hint{{"esc", "Close"}}
	case m.adding != 0:
		return []hint{{"↵", "Next"}, {"esc", "Cancel"}}
	case t == pTest && m.running:
		return []hint{{"esc", "Cancel test"}}
	case t == pTest:
		return []hint{{"↵", "Start"}, {"s", "Server"}, {"p", "Proxy"}, {"m", "Protocol"}, {"u", "Unit"}, {"h", "History"}}
	case t == pServers:
		return []hint{{"↑↓", "Move"}, {"↵", "Select"}, {"a", "Auto"}, {"r", "Refresh"}, {"esc", "Back"}}
	case t == pProxy:
		return []hint{{"↑↓", "Move"}, {"↵", "Use"}, {"t", "Test"}, {"n", "New"}, {"d", "Delete"}, {"esc", "Back"}}
	}
	if m.confirm {
		return []hint{{"y", "Yes, clear all"}, {"esc", "Keep"}}
	}
	return []hint{{"↑↓", "Move"}, {"↵", "Open"}, {"x", "Clear"}, {"esc", "Back"}}
}

func (m *model) hintLine() string {
	t := &m.t
	hs := m.hints()
	build := func(n int) string {
		var parts []string
		for _, h := range hs[:n] {
			parts = append(parts, t.key.Render(h.key)+" "+t.dim.Render(h.label))
		}
		return " " + strings.Join(parts, "  ")
	}
	right := t.key.Render("?") + " " + t.dim.Render("Help") + "  " + t.key.Render("q") + " " + t.dim.Render("Quit") + " "
	n := len(hs)
	for n > 1 && vis(build(n))+vis(right)+2 > m.w {
		n--
	}
	left := build(n)
	if vis(left)+vis(right)+2 > m.w {
		right = ""
	}
	return rightAlign(left, right, m.w)
}

func (m *model) proxyShort() string {
	d := m.a.settings.Proxy.Describe("")
	return d
}

func (m *model) serverInfo() (label, extra string) {
	srv := m.server
	if srv == nil && m.result != nil && !m.running {
		srv = &m.result.Server
	}
	if srv != nil {
		parts := []string{"#" + srv.ID}
		if m.proto != "" && m.running {
			parts = append(parts, m.proto)
		} else if m.result != nil && !m.running {
			parts = append(parts, m.result.Protocol)
		}
		if srv.Distance > 0 {
			parts = append(parts, fmt.Sprintf("%.0f km", srv.Distance))
		}
		return srv.Label(), strings.Join(parts, " · ")
	}
	if id := m.a.settings.Server; id != "" {
		for _, s := range m.servers {
			if s.ID == id {
				return s.Label(), "#" + id + " · chosen"
			}
		}
		return "Server #" + id, "chosen"
	}
	return "Automatic", fmt.Sprintf("best of the nearest %d", ookla.Nearby)
}

// track draws a progress meter whose unfilled part is a faint rail.
func (m *model) track(st lipgloss.Style, frac float64, w int) string {
	filled := strings.TrimRight(meter(frac, w, m.ascii), " -")
	rail, n := "░", w-vis(filled)
	if m.ascii {
		rail = "-"
	}
	return st.Render(filled) + m.t.faint.Render(strings.Repeat(rail, max(n, 0)))
}

func (m *model) spin() string {
	f := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	if m.ascii {
		f = []string{"|", "/", "-", "\\"}
	}
	return f[m.frame/1%len(f)]
}

func (m *model) stepper() string {
	t := &m.t
	steps := []string{"Ping", "Download", "Upload"}
	cur := -1
	switch m.phase {
	case "ping":
		cur = 0
	case "download":
		cur = 1
	case "upload":
		cur = 2
	}
	var parts []string
	for i, s := range steps {
		var mark string
		switch {
		case m.running && i == cur:
			mark = t.accent.Render(m.spin()) + " " + t.bold.Render(s)
		case (m.running && i < cur) || (!m.running && m.result != nil && m.err == nil):
			mark = t.ok.Render("✓") + " " + t.dim.Render(s)
		default:
			mark = t.faint.Render("○ " + s)
		}
		parts = append(parts, mark)
	}
	return strings.Join(parts, t.faint.Render("  ──  "))
}

func speedParts(mbps float64, unit string) (string, string) {
	if unit == "MBps" {
		v := mbps / 8
		if v >= 1000 {
			return fmt.Sprintf("%.2f", v/1000), "GB/s"
		}
		if v >= 100 {
			return fmt.Sprintf("%.1f", v), "MB/s"
		}
		return fmt.Sprintf("%.2f", v), "MB/s"
	}
	switch {
	case mbps >= 1000:
		return fmt.Sprintf("%.2f", mbps/1000), "Gbps"
	case mbps >= 100:
		return fmt.Sprintf("%.1f", mbps), "Mbps"
	}
	return fmt.Sprintf("%.2f", mbps), "Mbps"
}

func (m *model) dirBlock(arrow, label string, st lipgloss.Style, hex string, mbps float64, series []float64, total int, sub string, chartH int, topKey string) []string {
	t := &m.t
	num, unit := speedParts(mbps, m.unit())
	var out []string
	out = append(out, rightAlign("  "+st.Render(arrow+" "+label), sub+"  ", m.w))
	big := bigNumber(num, m.ascii)
	for i, row := range big {
		line := "  " + st.Bold(true).Render(row)
		if i == len(big)-1 {
			line += " " + t.dim.Render(unit)
		}
		out = append(out, line)
	}
	if chartH >= 2 && len(series) > 0 {
		peak := 0.0
		for _, v := range series {
			peak = max(peak, v)
		}
		top := niceCeil(peak * 1.1)
		if topKey != "" {
			top = max(top, m.top[topKey])
			m.top[topKey] = top
		}
		cw := m.w - 9
		chart := t.area(series, total, cw, chartH, top, hex, m.ascii)
		for i, row := range chart {
			gutter := strings.Repeat(" ", 6)
			switch i {
			case 0:
				gutter = rpad(axisLabel(top), 6)
			case chartH - 1:
				gutter = rpad("0", 6)
			}
			out = append(out, "  "+t.faint.Render(gutter)+" "+row)
		}
	}
	return out
}

func (m *model) testView() []string {
	t := &m.t
	w := m.w
	var out []string
	label, extra := m.serverInfo()
	out = append(out, "")
	out = append(out, "  "+t.accent.Render("◆ ")+t.bold.Render(trunc(label, w-34))+"  "+t.dim.Render(extra))
	client := m.a.settings.Proxy.Describe("")
	ci := ""
	if m.result != nil && !m.running {
		ci = strings.TrimSpace(m.result.ISP + "  " + m.result.ClientIP)
		if w < 80 {
			ci = m.result.ISP
		}
	}
	line := "  " + t.dim.Render("proxy ") + trunc(client, w/2)
	if ci != "" {
		line += t.dim.Render("   client ") + trunc(ci, w/3)
	}
	out = append(out, line, "")
	out = append(out, center(m.stepper(), w), "")

	dur := time.Duration(m.a.settings.DurationSec) * time.Second
	total := int(dur / (100 * time.Millisecond))
	avail := m.h - 3 - len(out)

	switch {
	case m.running && (m.phase == "directory" || m.phase == "select"):
		out = append(out, "", center(t.accent.Render(m.spin())+" "+t.dim.Render("finding the best Ookla server"), w))
		if m.phaseNote != "" {
			out = append(out, center(t.faint.Render(trunc(m.phaseNote, w-8)), w))
		}
	case m.running && m.phase == "ping":
		out = append(out, "", center(t.accent.Render(m.spin())+" "+t.dim.Render("measuring latency"), w))
		if m.pingMs > 0 {
			out = append(out, "", center(t.bold.Render(ms(m.pingMs)), w))
		}
	case m.running:
		down := m.phase == "download"
		st, hex, arrow, name := t.down, t.downHex, "↓", "DOWNLOAD"
		if !down {
			st, hex, arrow, name = t.up, t.upHex, "↑", "UPLOAD"
		}
		sub := t.dim.Render(fmt.Sprintf("%3.0f%%  ", m.frac*100)) + m.track(st, m.frac, 12)
		h := min(max(avail-6, 0), 12)
		out = append(out, m.dirBlock(arrow, name, st, hex, m.live, m.series[m.phase], total, sub, h, m.phase)...)
	case m.err != nil:
		out = append(out, "", "  "+t.bad.Render("✕ Test failed"), "")
		for _, l := range wrap(m.err.Error(), w-6) {
			out = append(out, "    "+t.text.Render(l))
		}
		out = append(out, "", "  "+t.dim.Render("Press ")+t.key.Render("↵")+t.dim.Render(" to retry, or ")+t.key.Render("p")+t.dim.Render(" to review the proxy."))
	case m.result != nil:
		out = append(out, m.resultView(avail)...)
	default:
		out = append(out, "",
			center(t.bold.Render("Ready when you are"), w),
			center(t.dim.Render("Press ")+t.key.Render("↵")+t.dim.Render(" to measure ping, jitter, download and upload."), w), "",
			center(t.faint.Render(fmt.Sprintf("%d s per direction · %d connections · %s protocol",
				m.a.settings.DurationSec, m.a.settings.Conns, m.a.settings.Protocol)), w))
	}
	return out
}

func (m *model) resultView(avail int) []string {
	t := &m.t
	r := m.result
	var out []string
	l := r.Ping
	out = append(out, center(t.dim.Render("PING ")+t.bold.Render(ms(l.Avg))+t.dim.Render("   JITTER ")+t.bold.Render(ms(l.Jitter))+
		t.dim.Render(fmt.Sprintf("   min %s · max %s", ms(l.Min), ms(l.Max))), m.w))
	blocks := 0
	if r.Download != nil {
		blocks++
	}
	if r.Upload != nil {
		blocks++
	}
	if blocks == 0 {
		return out
	}
	perBlock := (avail - 2) / blocks
	chartH := min(max(perBlock-5, 0), 10)
	add := func(arrow, name string, st lipgloss.Style, hex string, tr *ookla.Transfer) {
		if tr == nil {
			return
		}
		sub := t.dim.Render(fmt.Sprintf("peak %s · %s", speed(tr.PeakMbps, m.unit()), bytesText(tr.Bytes)))
		out = append(out, "")
		out = append(out, m.dirBlock(arrow, name, st, hex, tr.Mbps, tr.Series, len(tr.Series), sub, chartH, "")...)
	}
	add("↓", "DOWNLOAD", t.down, t.downHex, r.Download)
	add("↑", "UPLOAD", t.up, t.upHex, r.Upload)
	when := ago(r.Time, time.Now())
	out = append(out, "", center(t.faint.Render("measured "+when+" · saved to history"), m.w))
	return out
}

func wrap(s string, w int) []string {
	var out []string
	for _, para := range strings.Split(s, "\n") {
		line := ""
		for _, word := range strings.Fields(para) {
			if line != "" && len(line)+1+len(word) > w {
				out = append(out, line)
				line = ""
			}
			if line != "" {
				line += " "
			}
			line += word
		}
		out = append(out, line)
	}
	return out
}

func (m *model) listHeader(cols string) string {
	return "   " + m.t.faint.Render(cols)
}

// rowStyle highlights a whole row. Styled segments inside the row end with a
// reset that would cut the background short, so the background is re-applied
// after every reset.
func (m *model) rowStyle(selected bool, line string) string {
	if !selected {
		return line
	}
	probe := m.t.row.Render("X")
	prefix := probe[:strings.Index(probe, "X")]
	if prefix == "" { // no colour support: nothing to repaint
		return line
	}
	line += strings.Repeat(" ", max(0, m.w-vis(line)))
	return prefix + strings.ReplaceAll(line, "\x1b[0m", "\x1b[0m"+prefix) + "\x1b[0m"
}

func (m *model) serversView() []string {
	t := &m.t
	title := "  " + t.bold.Render("Servers") + t.dim.Render(fmt.Sprintf("  %d from Ookla's directory, nearest first", len(m.servers)))
	if m.loadingS {
		title = "  " + t.bold.Render("Servers") + "  " + t.accent.Render(m.spin()) + t.dim.Render(" asking Ookla...")
	} else if m.probing {
		title += "  " + t.accent.Render(m.spin()) + t.dim.Render(" measuring latency")
	}
	out := []string{title, m.listHeader(" " + pad("SERVER", max(10, m.w-46)) + rpad("DIST", 8) + rpad("PING", 10) + "  VIA")}
	if m.sErr != nil {
		for _, l := range wrap(m.sErr.Error(), m.w-6) {
			out = append(out, "    "+t.bad.Render(l))
		}
		return out
	}
	vis2 := m.listVis()
	m.sTop = topFor(m.sCursor, vis2)
	chosen := m.a.settings.Server
	for i := m.sTop; i <= len(m.servers) && len(out)-2 < vis2; i++ {
		sel := i == m.sCursor
		mark := " "
		if sel {
			mark = t.accent.Render("▌")
		}
		var line string
		if i == 0 {
			dot := t.faint.Render("○")
			if chosen == "" {
				dot = t.ok.Render("●")
			}
			line = mark + " " + dot + " " + t.bold.Render("Automatic") + t.dim.Render("  best of the nearest "+fmt.Sprint(ookla.Nearby))
		} else {
			s := m.servers[i-1]
			dot := t.faint.Render("○")
			if s.ID == chosen {
				dot = t.ok.Render("●")
			}
			pingTxt, via := t.faint.Render(rpad("-", 10)), ""
			if p, ok := m.probes[s.ID]; ok && p.Err == nil {
				pingTxt, via = t.text.Render(rpad(ms(p.Latency.Avg), 10)), t.dim.Render("  "+p.Protocol)
			} else if ok {
				via = t.bad.Render("  unreachable")
			}
			name := pad(trunc(s.Label(), max(10, m.w-46)), max(10, m.w-46))
			line = mark + " " + dot + " " + t.text.Render(name) + t.dim.Render(rpad(km(s.Distance), 8)) + pingTxt + via
		}
		out = append(out, m.rowStyle(sel, line))
	}
	return out
}

func (m *model) proxyView() []string {
	t := &m.t
	out := []string{"  " + t.bold.Render("Proxy") + t.dim.Render("  applies to the server list, HTTP tests and the TCP protocol"), ""}
	cur := m.a.settings.Proxy.Default
	for i, c := range m.proxyChoices() {
		sel := i == m.pCursor
		mark := " "
		if sel {
			mark = t.accent.Render("▌")
		}
		dot := t.faint.Render("○")
		if strings.EqualFold(c, cur) {
			dot = t.ok.Render("●")
		}
		desc := ""
		switch c {
		case "system":
			desc = "environment variables and OS settings"
		case "none":
			desc = "direct connection"
		default:
			desc = m.a.settings.Proxy.Describe(c)
			desc = strings.TrimPrefix(desc, c+" ")
		}
		line := mark + " " + dot + " " + t.text.Render(pad(c, 14)) + t.dim.Render(trunc(desc, m.w-24))
		out = append(out, m.rowStyle(sel, line))
	}
	out = append(out, "")
	switch {
	case m.adding == 1:
		out = append(out, "  "+t.accent.Render("New proxy name ")+string(m.addBuf)+t.accent.Render("▏"))
	case m.adding == 2:
		out = append(out, "  "+t.accent.Render("URL for "+m.addName+" ")+string(m.addBuf)+t.accent.Render("▏"),
			"  "+t.faint.Render(trunc("password as ${ENV_VAR}, e.g. socks5://me:${PROXY_PASS}@host:1080", m.w-4)))
	case m.testing:
		out = append(out, "  "+t.accent.Render(m.spin())+t.dim.Render(" testing exit IP, Ookla directory, TCP and HTTP protocols..."))
	default:
		for _, l := range m.testLines {
			style := t.text
			if strings.Contains(l, "blocked") || strings.Contains(l, "failed") || strings.HasPrefix(l, "error") {
				style = t.bad
			}
			out = append(out, "  "+style.Render(trunc(l, m.w-4)))
		}
		if len(m.testLines) == 0 {
			out = append(out, "  "+t.faint.Render("Press t to check a proxy: exit IP, directory, and whether the TCP protocol passes."))
		}
	}
	return out
}

func (m *model) historyView() []string {
	t := &m.t
	out := []string{"  " + t.bold.Render("History") + t.dim.Render(fmt.Sprintf("  %d saved results", len(m.hist)))}
	if len(m.hist) == 0 {
		return append(out, "", "  "+t.dim.Render("Nothing here yet. Run a test with ")+t.key.Render("↵")+t.dim.Render(" on the Test tab."))
	}
	barW := 12
	if m.w < 86 {
		barW = 0
	}
	head := pad("WHEN", 11) + rpad("PING", 9) + rpad("DOWN", 13) + rpad("UP", 13) + "  "
	if barW > 0 {
		head += pad("", barW+2)
	}
	head += "SERVER"
	out = append(out, "  "+t.faint.Render(head))
	maxDown := 0.0
	for _, r := range m.hist {
		if r.Download != nil {
			maxDown = max(maxDown, r.Download.Mbps)
		}
	}
	vis2 := m.listVis()
	top := topFor(m.hCursor, vis2)
	now := time.Now()
	for i := top; i < len(m.hist) && len(out)-2 < vis2; i++ {
		r := m.hist[len(m.hist)-1-i]
		sel := i == m.hCursor
		mark := " "
		if sel {
			mark = t.accent.Render("▌")
		}
		d, u := t.faint.Render(rpad("-", 13)), t.faint.Render(rpad("-", 13))
		bar := ""
		if r.Download != nil {
			d = t.down.Render(rpad(speed(r.Download.Mbps, m.unit()), 13))
			if barW > 0 && maxDown > 0 {
				bar = t.down.Render(meter(r.Download.Mbps/maxDown, barW, m.ascii)) + "  "
			}
		} else if barW > 0 {
			bar = strings.Repeat(" ", barW+2)
		}
		if r.Upload != nil {
			u = t.up.Render(rpad(speed(r.Upload.Mbps, m.unit()), 13))
		}
		line := mark + " " + t.dim.Render(pad(ago(r.Time, now), 11)) + t.text.Render(rpad(ms(r.Ping.Avg), 9)) + d + u + "  " + bar +
			t.text.Render(trunc(r.Server.Label(), max(8, m.w-12-9-26-barW-8))) + " " + t.faint.Render(r.Protocol)
		out = append(out, m.rowStyle(sel, line))
	}
	if m.confirm {
		out = append(out, "", "  "+t.warn.Render("Clear all saved results? ")+t.key.Render("y")+t.dim.Render(" to confirm"))
	}
	return out
}

func (m *model) helpView() []string {
	t := &m.t
	rows := [][2]string{
		{"Navigate", ""}, {"1-4 · Tab", "switch page"}, {"↑ ↓ · j k", "move in lists"}, {"esc", "back, or cancel a running test"}, {"q · ctrl+c", "quit"},
		{"Test", ""}, {"↵ · space · r", "start or cancel"}, {"s p h", "servers · proxy · history"}, {"m", "protocol: auto → tcp → http"}, {"u", "Mbps ↔ MB/s"},
		{"Proxy page", ""}, {"↵", "use the highlighted proxy"}, {"t", "test exit IP, directory, TCP and HTTP"}, {"n · d", "add · delete a saved proxy"},
	}
	out := []string{""}
	for _, r := range rows {
		if r[1] == "" {
			out = append(out, "", "  "+t.accent.Render(r[0]))
			continue
		}
		out = append(out, "    "+t.key.Render(pad(r[0], 16))+t.dim.Render(r[1]))
	}
	out = append(out, "", "  "+t.faint.Render("TCP is Ookla's native protocol; HTTP is the fallback for networks that only pass HTTPS."))
	return out
}
