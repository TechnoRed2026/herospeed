package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TechnoRed2026/herospeed/internal/ookla"
	"github.com/TechnoRed2026/herospeed/internal/store"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

func sampleResult(ago time.Duration, down, up float64) ookla.Result {
	series := func(base float64) []float64 {
		s := make([]float64, 20)
		for i := range s {
			s[i] = base * (0.55 + 0.45*float64(min(i, 6))/6) * (1 + 0.06*float64(i%3-1))
		}
		return s
	}
	return ookla.Result{
		Time: time.Now().Add(-ago), Protocol: "tcp", Proxy: "none", ClientIP: "203.0.113.7", ISP: "Example ISP",
		Server:   ookla.Server{ID: "4087", Name: "Frankfurt", Sponsor: "Example Net", Country: "Germany", Distance: 12},
		Ping:     ookla.Latency{Min: 11.2, Avg: 12.3, Max: 15.8, Jitter: 1.1},
		Download: &ookla.Transfer{Mbps: down, PeakMbps: down * 1.2, Bytes: int64(down * 1e6 / 8 * 10), Seconds: 10, Series: series(down)},
		Upload:   &ookla.Transfer{Mbps: up, PeakMbps: up * 1.1, Bytes: int64(up * 1e6 / 8 * 10), Seconds: 10, Series: series(up)},
	}
}

func testModel(t *testing.T) *model {
	t.Helper()
	a, _, _ := testApp(t)
	a.settings.Accepted = true
	m := newModel(a, context.Background())
	m.w, m.h = 100, 30
	return m
}

func press(m *model, keys ...string) {
	for _, k := range keys {
		var msg tea.KeyMsg
		switch k {
		case "enter":
			msg = tea.KeyMsg{Type: tea.KeyEnter}
		case "esc":
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		case "tab":
			msg = tea.KeyMsg{Type: tea.KeyTab}
		case "down":
			msg = tea.KeyMsg{Type: tea.KeyDown}
		case "up":
			msg = tea.KeyMsg{Type: tea.KeyUp}
		case "backspace":
			msg = tea.KeyMsg{Type: tea.KeyBackspace}
		default:
			msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		}
		m.Update(msg)
	}
}

func TestPageKeys(t *testing.T) {
	m := testModel(t)
	m.servers = []ookla.Server{{ID: "1", Name: "A"}} // skip the network fetch
	for _, c := range []struct {
		key  string
		want page
	}{{"2", pServers}, {"3", pProxy}, {"4", pHistory}, {"tab", pTest}, {"1", pTest}} {
		press(m, c.key)
		if m.page != c.want {
			t.Fatalf("after %q page = %v, want %v", c.key, m.page, c.want)
		}
	}
	press(m, "4", "esc")
	if m.page != pTest {
		t.Fatal("esc must return to the test page")
	}
	press(m, "?")
	if !m.help {
		t.Fatal("? opens help")
	}
	press(m, "esc")
	if m.help {
		t.Fatal("esc closes help")
	}
}

func TestUnitAndProtocolToggles(t *testing.T) {
	m := testModel(t)
	press(m, "u", "m")
	s, _ := store.LoadSettings(m.a.dir)
	if s.Unit != "MBps" || s.Protocol != "tcp" {
		t.Fatalf("saved %+v", s)
	}
	press(m, "m", "m")
	if m.a.settings.Protocol != "auto" {
		t.Fatalf("protocol cycle ended at %q", m.a.settings.Protocol)
	}
}

func TestChooseServerPersists(t *testing.T) {
	m := testModel(t)
	m.servers = []ookla.Server{{ID: "11", Name: "One"}, {ID: "22", Name: "Two"}}
	press(m, "2", "down", "down", "enter")
	if m.a.settings.Server != "22" || m.page != pTest {
		t.Fatalf("server=%q page=%v", m.a.settings.Server, m.page)
	}
	press(m, "2", "a")
	if m.a.settings.Server != "" {
		t.Fatal("a must restore automatic selection")
	}
}

func TestAddProxyFlow(t *testing.T) {
	m := testModel(t)
	press(m, "3", "n")
	if m.adding != 1 {
		t.Fatal("n must start adding")
	}
	press(m, "o", "f", "f", "i", "c", "e", "enter")
	if m.adding != 2 || m.addName != "office" {
		t.Fatalf("adding=%d name=%q", m.adding, m.addName)
	}
	press(m, "1", "3") // typing while adding must not switch pages
	if m.page != pProxy {
		t.Fatal("digits typed into the field switched pages")
	}
	press(m, "backspace", "backspace")
	for _, r := range "socks5://me:${PW}@proxy.example:1080" {
		press(m, string(r))
	}
	press(m, "enter")
	if m.adding != 0 || m.a.settings.Proxy.Named["office"] == "" {
		t.Fatalf("not saved: %+v", m.a.settings.Proxy.Named)
	}
	press(m, "enter") // cursor moved to the new entry
	if m.a.settings.Proxy.Default != "office" {
		t.Fatalf("default = %q", m.a.settings.Proxy.Default)
	}
	press(m, "d")
	if _, ok := m.a.settings.Proxy.Named["office"]; ok || m.a.settings.Proxy.Default != "system" {
		t.Fatal("d must delete the saved proxy and fall back to system")
	}
	press(m, "n", "x", "enter", "n", "o", "t", "-", "a", "-", "u", "r", "l", "enter")
	if m.adding != 2 || len(m.a.settings.Proxy.Named) != 0 {
		t.Fatal("an invalid URL must not be saved")
	}
	if !strings.Contains(m.notice, "proxy") {
		t.Fatalf("no explanation for the invalid URL: %q", m.notice)
	}
}

func TestHistoryClearNeedsConfirmation(t *testing.T) {
	m := testModel(t)
	for _, r := range []ookla.Result{sampleResult(time.Hour, 300, 40), sampleResult(time.Minute, 500, 60)} {
		store.AppendHistory(m.a.dir, r)
		m.hist = append(m.hist, r)
	}
	press(m, "4", "x", "esc")
	if len(m.hist) != 2 {
		t.Fatal("esc must keep history")
	}
	press(m, "x", "n")
	if len(m.hist) != 2 {
		t.Fatal("only y confirms")
	}
	press(m, "x", "y")
	if len(m.hist) != 0 {
		t.Fatal("y clears")
	}
	if h, _ := store.LoadHistory(m.a.dir); len(h) != 0 {
		t.Fatal("history file not cleared")
	}
}

// Every screen must fit the terminal exactly at every size we claim to support.
func TestViewsFitTerminal(t *testing.T) {
	lipgloss.SetColorProfile(termenv.Ascii)
	for _, ascii := range []bool{false, true} {
		for _, size := range [][2]int{{46, 14}, {60, 20}, {80, 24}, {120, 40}, {200, 60}} {
			for name, setup := range screens() {
				m := testModel(t)
				m.ascii = ascii
				m.w, m.h = size[0], size[1]
				setup(m)
				lines := strings.Split(m.View(), "\n")
				if len(lines) != m.h {
					t.Errorf("%s %dx%d ascii=%v: %d lines, want %d", name, m.w, m.h, ascii, len(lines), m.h)
				}
				for i, l := range lines {
					if lipgloss.Width(l) > m.w {
						t.Errorf("%s %dx%d ascii=%v: line %d is %d wide: %q", name, m.w, m.h, ascii, i, lipgloss.Width(l), l)
						break
					}
				}
			}
		}
	}
	m := testModel(t)
	m.w, m.h = 30, 10
	if !strings.Contains(m.View(), "at least 46x14") {
		t.Error("tiny terminals must get an explanation")
	}
}

func screens() map[string]func(*model) {
	res := sampleResult(3*time.Minute, 502.4, 64.8)
	hist := func(m *model) {
		for i, d := range []float64{210, 340, 480, 502, 390, 120, 455} {
			r := sampleResult(time.Duration(7-i)*time.Hour, d, d/8)
			m.hist = append(m.hist, r)
		}
	}
	running := func(phase string, series []float64) func(*model) {
		return func(m *model) {
			m.running, m.phase = true, phase
			m.server = &res.Server
			m.proto, m.pingMs = "tcp", 12.3
			m.frac, m.live = 0.45, series[len(series)-1]
			m.series[phase] = series
		}
	}
	ramp := make([]float64, 45)
	for i := range ramp {
		ramp[i] = 120 + 380*(1-1/(1+float64(i)/6))
	}
	return map[string]func(*model){
		"idle":     func(m *model) { m.result = nil },
		"result":   func(m *model) { m.result = &res },
		"download": running("download", ramp),
		"upload":   running("upload", ramp[:20]),
		"selecting": func(m *model) {
			m.running, m.phase, m.phaseNote = true, "select", "testing latency to 5 nearby servers"
		},
		"pinging": func(m *model) { m.running, m.phase, m.pingMs = true, "ping", 13.4 },
		"error": func(m *model) {
			m.err = fmt.Errorf("proxy refused CONNECT to speed.example.net:8080 (HTTP 403)\n  hint: many HTTP proxies only allow CONNECT to port 443. Use --protocol http, or a SOCKS5 proxy")
		},
		"servers": func(m *model) {
			m.page = pServers
			for i := range 30 {
				m.servers = append(m.servers, ookla.Server{ID: fmt.Sprint(4000 + i), Name: fmt.Sprintf("City %d", i), Sponsor: "Some Fibre Network", Distance: float64(10 + i*37)})
			}
			m.probes["4001"] = ookla.Probe{Server: m.servers[1], Protocol: "tcp", Latency: ookla.Latency{Avg: 9.8}}
			m.probes["4002"] = ookla.Probe{Server: m.servers[2], Err: fmt.Errorf("x")}
			m.sCursor = 25
		},
		"servers-loading": func(m *model) { m.page, m.loadingS = pServers, true },
		"servers-error": func(m *model) {
			m.page, m.sErr = pServers, fmt.Errorf("Ookla directory: proxyconnect tcp: connection refused")
		},
		"proxy": func(m *model) {
			m.page = pProxy
			m.a.settings.Proxy.Named["office"] = "socks5://alice:${PW}@proxy.example:1080"
			m.a.settings.Proxy.Named["lab"] = "http://10.1.1.1:3128"
			m.a.settings.Proxy.Default = "office"
			m.testLines = []string{"proxy      office (socks5://proxy.example:1080)", "exit IP    198.51.100.4", "directory  ok, 3 servers near the exit",
				"tcp        ok, 9.1 ms to Frankfurt - Example Net", "http       blocked: unexpected speed test response"}
		},
		"proxy-adding": func(m *model) { m.page, m.adding, m.addName, m.addBuf = pProxy, 2, "lab", []rune("socks5://") },
		"history":      func(m *model) { m.page = pHistory; hist(m); m.hCursor = 2 },
		"history-empty": func(m *model) {
			m.page, m.hist = pHistory, nil
		},
		"history-confirm": func(m *model) { m.page = pHistory; hist(m); m.confirm = true },
		"help":            func(m *model) { m.help = true },
		"notice":          func(m *model) { m.notice = "protocol: tcp" },
	}
}

// HEROSPEED_SHOTS=/dir go test -run TestShots ./cmd/herospeed/ writes ANSI dumps.
func TestShots(t *testing.T) {
	dir := os.Getenv("HEROSPEED_SHOTS")
	if dir == "" {
		t.Skip("set HEROSPEED_SHOTS to write screen dumps")
	}
	lipgloss.SetColorProfile(termenv.TrueColor)
	os.MkdirAll(dir, 0o755)
	sizes := map[string][2]int{"": {110, 34}, "-narrow": {62, 24}}
	for name, setup := range screens() {
		for suffix, size := range sizes {
			m := testModel(t)
			m.w, m.h = size[0], size[1]
			m.frame, m.ascii = 3, false
			setup(m)
			os.WriteFile(filepath.Join(dir, name+suffix+".ans"), []byte(m.View()), 0o644)
		}
	}
}

func TestEndToEndTestRun(t *testing.T) {
	addr, _ := fakeServer(t)
	fakeDirectory(t, addr)
	m := testModel(t)
	m.a.settings.DurationSec = 3
	m.a.settings.Conns = 2
	m.a.settings.Proxy.Default = "none"
	cmd := m.start()
	if cmd == nil || !m.running {
		t.Fatal("start did not launch a test")
	}
	if m.start() != nil {
		t.Fatal("a second start while running must be ignored")
	}
	deadline := time.After(40 * time.Second)
	sawDownload := false
	for m.running {
		select {
		case msg := <-m.events:
			m.Update(msg)
			if p, ok := msg.(progressMsg); ok && p.Phase == "download" && p.Mbps > 0 {
				sawDownload = true
			}
		case <-deadline:
			t.Fatal("test did not finish")
		}
	}
	if m.err != nil || m.result == nil {
		t.Fatalf("err=%v result=%v", m.err, m.result)
	}
	if !sawDownload || len(m.series["download"]) < 10 || len(m.series["upload"]) < 10 {
		t.Fatalf("live samples missing: down=%d up=%d", len(m.series["download"]), len(m.series["upload"]))
	}
	if len(m.hist) != 1 {
		t.Fatalf("history len = %d", len(m.hist))
	}
	lipgloss.SetColorProfile(termenv.Ascii)
	if v := m.View(); !strings.Contains(v, "DOWNLOAD") || !strings.Contains(v, "UPLOAD") || !strings.Contains(v, "Testville") {
		t.Fatalf("result view:\n%s", v)
	}
}

func TestCancelRunningTest(t *testing.T) {
	addr, _ := fakeServer(t)
	fakeDirectory(t, addr)
	m := testModel(t)
	m.a.settings.Proxy.Default = "none"
	m.start()
	time.Sleep(500 * time.Millisecond)
	press(m, "esc")
	deadline := time.After(10 * time.Second)
	for m.running {
		select {
		case msg := <-m.events:
			m.Update(msg)
		case <-deadline:
			t.Fatal("cancel did not stop the test")
		}
	}
	if m.result != nil || m.err != nil || m.notice == "" {
		t.Fatalf("after cancel: result=%v err=%v notice=%q", m.result, m.err, m.notice)
	}
}
