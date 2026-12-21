package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/TechnoRed2026/herospeed/internal/ookla"
	"github.com/TechnoRed2026/herospeed/internal/store"
	tea "github.com/charmbracelet/bubbletea"
)

type page int

const (
	pTest page = iota
	pServers
	pProxy
	pHistory
)

var pageNames = []string{"Test", "Servers", "Proxy", "History"}

type (
	progressMsg ookla.Progress
	doneMsg     struct {
		res ookla.Result
		err error
	}
	serversMsg struct {
		list []ookla.Server
		err  error
	}
	probesMsg    []ookla.Probe
	proxyTestMsg struct {
		lines []string
		err   error
	}
	tickMsg time.Time
)

type model struct {
	a      *app
	ctx    context.Context
	w, h   int
	t      theme
	ascii  bool
	page   page
	help   bool
	notice string
	frame  int

	// test
	running   bool
	cancel    context.CancelFunc
	events    chan tea.Msg
	phase     string
	phaseNote string
	frac      float64
	live      float64
	pingMs    float64
	server    *ookla.Server
	proto     string
	series    map[string][]float64
	result    *ookla.Result
	err       error

	// servers
	servers  []ookla.Server
	probes   map[string]ookla.Probe
	loadingS bool
	probing  bool
	sErr     error
	sCursor  int
	sTop     int

	// proxy
	pCursor   int
	testing   bool
	testLines []string
	adding    int // 0 off, 1 name, 2 url
	addName   string
	addBuf    []rune

	// history
	hist    []ookla.Result
	hCursor int
	confirm bool

	top  map[string]float64
	tabX [][2]int
}

func (a *app) tui(ctx context.Context) error {
	if err := a.acceptNotice(false); err != nil {
		return err
	}
	m := newModel(a, ctx)
	_, err := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithContext(ctx)).Run()
	if m.cancel != nil {
		m.cancel()
	}
	if err != nil && ctx.Err() != nil {
		return nil
	}
	return err
}

func newModel(a *app, ctx context.Context) *model {
	m := &model{a: a, ctx: ctx, w: 100, h: 30, t: newTheme(),
		ascii: os.Getenv("HEROSPEED_ASCII") != "" || os.Getenv("TERM") == "linux",
		top:   map[string]float64{}, series: map[string][]float64{}, probes: map[string]ookla.Probe{}}
	m.hist, _ = store.LoadHistory(a.dir)
	if n := len(m.hist); n > 0 {
		r := m.hist[n-1]
		m.result = &r
		m.hCursor = 0
	}
	return m
}

func (m *model) Init() tea.Cmd { return tick() }

func tick() tea.Cmd {
	return tea.Tick(120*time.Millisecond, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func wait(ch <-chan tea.Msg) tea.Cmd { return func() tea.Msg { return <-ch } }

func (m *model) unit() string { return m.a.settings.Unit }

func (m *model) settings() *store.Settings { return &m.a.settings }

func (m *model) say(format string, args ...any) { m.notice = fmt.Sprintf(format, args...) }

// start launches a test in the background and streams progress back.
func (m *model) start() tea.Cmd {
	if m.running {
		return nil
	}
	o, err := m.a.engine("")
	if err != nil {
		m.err, m.result = err, nil
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	ch := make(chan tea.Msg, 128)
	m.events, m.cancel, m.running = ch, cancel, true
	m.err, m.result, m.server, m.proto = nil, nil, nil, ""
	m.phase, m.frac, m.live, m.pingMs, m.notice = "directory", 0, 0, 0, ""
	m.series = map[string][]float64{}
	o.Progress = func(p ookla.Progress) {
		select {
		case ch <- progressMsg(p):
		case <-ctx.Done():
		}
	}
	dir := m.a.dir
	go func() {
		res, err := ookla.Run(ctx, o)
		if err == nil {
			_ = store.AppendHistory(dir, res)
		}
		ch <- doneMsg{res, explain(err, o)}
	}()
	return wait(ch)
}

func (m *model) loadServers() tea.Cmd {
	if m.loadingS {
		return nil
	}
	o, err := m.a.engine("")
	if err != nil {
		m.sErr = err
		return nil
	}
	m.loadingS, m.sErr = true, nil
	ctx := m.ctx
	return func() tea.Msg {
		l, err := ookla.Servers(ctx, o.Client, 30, "")
		return serversMsg{l, explain(err, o)}
	}
}

func (m *model) probeServers() tea.Cmd {
	if m.probing || len(m.servers) == 0 {
		return nil
	}
	o, err := m.a.engine("")
	if err != nil {
		m.sErr = err
		return nil
	}
	m.probing = true
	ctx, list := m.ctx, append([]ookla.Server(nil), m.servers...)
	return func() tea.Msg { return probesMsg(ookla.ProbeServers(ctx, o, list, 3)) }
}

func (m *model) runProxyTest(choice string) tea.Cmd {
	if m.testing {
		return nil
	}
	m.testing, m.testLines = true, nil
	cfg, ctx := m.a.settings.Proxy, m.ctx
	o, oerr := m.a.engine(choice)
	return func() tea.Msg {
		var lines []string
		add := func(f string, a ...any) { lines = append(lines, fmt.Sprintf(f, a...)) }
		add("proxy      %s", cfg.Describe(choice))
		if oerr != nil {
			return proxyTestMsg{lines, oerr}
		}
		ip, err := cfg.Test(ctx, choice)
		if err != nil {
			add("exit IP    failed: %v", err)
			return proxyTestMsg{lines, nil}
		}
		add("exit IP    %s", strings.TrimPrefix(ip, "Exit IP: "))
		servers, err := ookla.Servers(ctx, o.Client, 3, "")
		if err != nil {
			add("directory  failed: %v", err)
			return proxyTestMsg{lines, nil}
		}
		add("directory  ok, %d servers near the exit", len(servers))
		for _, proto := range []string{"tcp", "http"} {
			o.Protocol = proto
			p := ookla.ProbeServers(ctx, o, servers[:1], 3)[0]
			if p.Err != nil {
				add("%-10s blocked: %v", proto, p.Err)
			} else {
				add("%-10s ok, %s to %s", proto, ms(p.Latency.Avg), p.Server.Label())
			}
		}
		return proxyTestMsg{lines, nil}
	}
}
