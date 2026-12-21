package main

import (
	"sort"
	"strings"

	"github.com/TechnoRed2026/herospeed/internal/ookla"
	"github.com/TechnoRed2026/herospeed/internal/store"
	tea "github.com/charmbracelet/bubbletea"
)

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
	case tickMsg:
		m.frame++
		return m, tick()
	case progressMsg:
		m.progress(ookla.Progress(msg))
		return m, wait(m.events)
	case doneMsg:
		m.running = false
		m.cancel = nil
		m.phase = "done"
		if msg.err != nil {
			m.err = msg.err
			if m.ctx.Err() == nil && strings.Contains(msg.err.Error(), "context canceled") {
				m.err, m.notice = nil, "test cancelled"
			}
			return m, nil
		}
		res := msg.res
		m.result = &res
		m.hist = append(m.hist, res)
		m.hCursor = 0
		return m, nil
	case serversMsg:
		m.loadingS = false
		m.servers, m.sErr = msg.list, msg.err
		m.sCursor, m.sTop = 0, 0
		return m, m.probeServers()
	case probesMsg:
		m.probing = false
		for _, p := range msg {
			m.probes[p.Server.ID] = p
		}
	case proxyTestMsg:
		m.testing = false
		m.testLines = msg.lines
		if msg.err != nil {
			m.testLines = append(m.testLines, "error: "+msg.err.Error())
		}
	case tea.MouseMsg:
		return m.mouse(msg)
	case tea.KeyMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m *model) progress(p ookla.Progress) {
	m.phase, m.frac, m.live = p.Phase, p.Fraction, p.Mbps
	if p.Note != "" {
		m.phaseNote = p.Note
	}
	if p.Server != nil {
		m.server = p.Server
	}
	if p.Protocol != "" {
		m.proto = p.Protocol
	}
	switch p.Phase {
	case "ping":
		if p.Ping > 0 {
			m.pingMs = p.Ping
		}
	case "download", "upload":
		if p.Fraction < 1 {
			m.series[p.Phase] = append(m.series[p.Phase], p.Mbps)
		}
	}
}

func (m *model) cancelTest() {
	if m.running && m.cancel != nil {
		m.cancel()
	}
}

func (m *model) goPage(p page) tea.Cmd {
	if m.adding != 0 {
		return nil
	}
	m.page, m.help, m.confirm = p, false, false
	if p == pServers && m.servers == nil && !m.loadingS {
		return m.loadServers()
	}
	return nil
}

func (m *model) key(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	s := k.String()
	m.notice = ""
	if m.adding != 0 {
		return m, m.addKey(k)
	}
	switch s {
	case "ctrl+c":
		m.cancelTest()
		return m, tea.Quit
	case "q":
		if m.help {
			m.help = false
			return m, nil
		}
		m.cancelTest()
		return m, tea.Quit
	case "?":
		m.help = !m.help
		return m, nil
	case "esc":
		switch {
		case m.help:
			m.help = false
		case m.confirm:
			m.confirm = false
		case m.running:
			m.cancelTest()
		case m.page != pTest:
			m.page = pTest
		}
		return m, nil
	case "1", "2", "3", "4":
		return m, m.goPage(page(s[0] - '1'))
	case "tab":
		return m, m.goPage((m.page + 1) % 4)
	case "shift+tab":
		return m, m.goPage((m.page + 3) % 4)
	case "u":
		st := m.settings()
		if st.Unit == "mbps" {
			st.Unit = "MBps"
		} else {
			st.Unit = "mbps"
		}
		m.persist()
		return m, nil
	case "m":
		st := m.settings()
		next := map[string]string{"auto": "tcp", "tcp": "http", "http": "auto"}
		st.Protocol = next[st.Protocol]
		m.persist()
		m.say("protocol: %s", st.Protocol)
		return m, nil
	}
	if m.help {
		return m, nil
	}
	switch m.page {
	case pTest:
		return m.testKey(s)
	case pServers:
		return m.serversKey(s)
	case pProxy:
		return m.proxyKey(s)
	case pHistory:
		return m.historyKey(s)
	}
	return m, nil
}

func (m *model) persist() {
	if err := m.a.save(); err != nil {
		m.say("could not save settings: %v", err)
	}
}

func (m *model) testKey(s string) (tea.Model, tea.Cmd) {
	switch s {
	case "enter", " ", "r":
		if m.running {
			m.cancelTest()
			return m, nil
		}
		return m, m.start()
	case "s":
		return m, m.goPage(pServers)
	case "p":
		return m, m.goPage(pProxy)
	case "h":
		return m, m.goPage(pHistory)
	}
	return m, nil
}

func (m *model) listMove(s string, cursor *int, n int) bool {
	switch s {
	case "up", "k":
		*cursor = max(0, *cursor-1)
	case "down", "j":
		*cursor = min(n-1, *cursor+1)
	case "home", "g":
		*cursor = 0
	case "end", "G":
		*cursor = max(0, n-1)
	case "pgup":
		*cursor = max(0, *cursor-10)
	case "pgdown":
		*cursor = min(max(0, n-1), *cursor+10)
	default:
		return false
	}
	return true
}

func (m *model) serversKey(s string) (tea.Model, tea.Cmd) {
	n := len(m.servers) + 1 // row 0 is "Automatic"
	if m.listMove(s, &m.sCursor, n) {
		return m, nil
	}
	switch s {
	case "enter":
		return m, m.chooseServer(m.sCursor)
	case "a":
		return m, m.chooseServer(0)
	case "r":
		m.servers, m.probes = nil, map[string]ookla.Probe{}
		return m, m.loadServers()
	}
	return m, nil
}

func (m *model) chooseServer(row int) tea.Cmd {
	st := m.settings()
	if row == 0 {
		st.Server = ""
		m.say("server: automatic (best of the nearest %d)", ookla.Nearby)
	} else if row-1 < len(m.servers) {
		sv := m.servers[row-1]
		st.Server = sv.ID
		m.say("server: %s", sv.Label())
	}
	m.persist()
	m.page = pTest
	return nil
}

// proxyChoices lists system, none, then saved names alphabetically.
func (m *model) proxyChoices() []string {
	names := make([]string, 0, len(m.settings().Proxy.Named))
	for n := range m.settings().Proxy.Named {
		names = append(names, n)
	}
	sort.Strings(names)
	return append([]string{"system", "none"}, names...)
}

func (m *model) proxyKey(s string) (tea.Model, tea.Cmd) {
	choices := m.proxyChoices()
	if m.listMove(s, &m.pCursor, len(choices)) {
		return m, nil
	}
	cur := choices[min(m.pCursor, len(choices)-1)]
	switch s {
	case "enter":
		m.settings().Proxy.Default = cur
		m.persist()
		m.say("proxy: %s", m.settings().Proxy.Describe(""))
	case "t":
		return m, m.runProxyTest(cur)
	case "n":
		m.adding, m.addName, m.addBuf = 1, "", nil
	case "d", "delete":
		if _, ok := m.settings().Proxy.Named[cur]; ok {
			delete(m.settings().Proxy.Named, cur)
			if m.settings().Proxy.Default == cur {
				m.settings().Proxy.Default = "system"
			}
			m.pCursor = min(m.pCursor, len(m.proxyChoices())-1)
			m.persist()
		}
	}
	return m, nil
}

// addKey edits the name, then the URL, of a new proxy.
func (m *model) addKey(k tea.KeyMsg) tea.Cmd {
	switch k.Type {
	case tea.KeyEsc, tea.KeyCtrlC:
		m.adding, m.addBuf = 0, nil
	case tea.KeyBackspace:
		if len(m.addBuf) > 0 {
			m.addBuf = m.addBuf[:len(m.addBuf)-1]
		}
	case tea.KeyEnter:
		text := strings.TrimSpace(string(m.addBuf))
		if text == "" {
			return nil
		}
		if m.adding == 1 {
			if strings.EqualFold(text, "system") || strings.EqualFold(text, "none") || strings.Contains(text, "://") {
				m.say("invalid name")
				return nil
			}
			m.addName, m.addBuf, m.adding = text, nil, 2
			return nil
		}
		trial := m.settings().Proxy
		trial.Named = map[string]string{m.addName: text}
		if _, err := trial.Client(m.addName); err != nil && !strings.Contains(err.Error(), "environment variable") {
			m.say("%v", err)
			return nil
		}
		m.settings().Proxy.Named[m.addName] = text
		m.persist()
		m.say("added %s - press t to test it, enter to use it", m.addName)
		m.adding, m.addBuf = 0, nil
		for i, c := range m.proxyChoices() {
			if c == m.addName {
				m.pCursor = i
			}
		}
	case tea.KeyRunes, tea.KeySpace:
		if len(m.addBuf) < 300 {
			m.addBuf = append(m.addBuf, k.Runes...)
			if k.Type == tea.KeySpace {
				m.addBuf = append(m.addBuf, ' ')
			}
		}
	}
	return nil
}

func (m *model) historyKey(s string) (tea.Model, tea.Cmd) {
	if m.confirm {
		if s == "y" {
			_ = store.ClearHistory(m.a.dir)
			m.hist, m.result = nil, nil
			m.say("history cleared")
		}
		m.confirm = false
		return m, nil
	}
	if m.listMove(s, &m.hCursor, len(m.hist)) {
		return m, nil
	}
	switch s {
	case "x":
		if len(m.hist) > 0 {
			m.confirm = true
		}
	case "enter":
		if n := len(m.hist); n > 0 {
			r := m.hist[n-1-m.hCursor]
			m.result, m.err, m.page = &r, nil, pTest
		}
	}
	return m, nil
}

func (m *model) mouse(e tea.MouseMsg) (tea.Model, tea.Cmd) {
	if e.Action != tea.MouseActionPress {
		return m, nil
	}
	switch e.Button {
	case tea.MouseButtonWheelUp:
		return m.key(tea.KeyMsg{Type: tea.KeyUp})
	case tea.MouseButtonWheelDown:
		return m.key(tea.KeyMsg{Type: tea.KeyDown})
	case tea.MouseButtonLeft:
	default:
		return m, nil
	}
	if e.Y == 0 {
		for i, r := range m.tabX {
			if e.X >= r[0] && e.X < r[1] {
				return m, m.goPage(page(i))
			}
		}
		return m, nil
	}
	if m.help || m.adding != 0 {
		return m, nil
	}
	row := e.Y - listTop
	switch m.page {
	case pServers:
		if i := topFor(m.sCursor, m.listVis()) + row; row >= 0 && i <= len(m.servers) {
			if i == m.sCursor {
				return m, m.chooseServer(i)
			}
			m.sCursor = i
		}
	case pProxy:
		if row >= 0 && row < len(m.proxyChoices()) {
			if row == m.pCursor {
				return m.proxyKey("enter")
			}
			m.pCursor = row
		}
	case pHistory:
		if i := topFor(m.hCursor, m.listVis()) + row; row >= 0 && i < len(m.hist) {
			m.hCursor = i
		}
	}
	return m, nil
}
