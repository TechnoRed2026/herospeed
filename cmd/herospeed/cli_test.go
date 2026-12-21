package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TechnoRed2026/herospeed/internal/ookla"
	"github.com/TechnoRed2026/herospeed/internal/store"
)

// fakeServer is a minimal Ookla TCP endpoint.
func fakeServer(t *testing.T) (addr string, hits *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	hits = new(atomic.Int32)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			hits.Add(1)
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				chunk := bytes.Repeat([]byte("z"), 64<<10)
				for {
					line, err := br.ReadString('\n')
					if err != nil {
						return
					}
					f := strings.Fields(line)
					switch f[0] {
					case "HI":
						io.WriteString(c, "HELLO 2.9 (fake)\n")
					case "PING":
						io.WriteString(c, "PONG 1\n")
					case "DOWNLOAD":
						n, _ := strconv.Atoi(f[1])
						for n > 0 {
							k := min(n, len(chunk))
							if _, err := c.Write(chunk[:k]); err != nil {
								return
							}
							n -= k
						}
					case "UPLOAD":
						n, _ := strconv.Atoi(f[1])
						if _, err := io.CopyN(io.Discard, br, int64(n-len(line))); err != nil {
							return
						}
						fmt.Fprintf(c, "OK %d 1\n", n)
					}
				}
			}()
		}
	}()
	return ln.Addr().String(), hits
}

func fakeDirectory(t *testing.T, hostPort string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `[{"id":"4087","name":"Testville","sponsor":"Fake Net","country":"Nowhere","host":%q,"url":"https://fake.example.net/speedtest/upload.php","distance":42}]`, hostPort)
	}))
	oldDir, oldCfg, oldLocal := ookla.DirectoryURL, ookla.ConfigURL, ookla.AllowLocalHosts
	ookla.DirectoryURL, ookla.ConfigURL, ookla.AllowLocalHosts = srv.URL, "http://127.0.0.1:1/", true
	t.Cleanup(func() {
		srv.Close()
		ookla.DirectoryURL, ookla.ConfigURL, ookla.AllowLocalHosts = oldDir, oldCfg, oldLocal
	})
}

func testApp(t *testing.T) (*app, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HEROSPEED_CONFIG", dir)
	var out, errb bytes.Buffer
	a := &app{out: &out, err: &errb, dir: dir, settings: store.Defaults()}
	a.settings.Proxy.Default = "none"
	return a, &out, &errb
}

func TestRunJSONAndHistory(t *testing.T) {
	addr, hits := fakeServer(t)
	fakeDirectory(t, addr)
	a, out, _ := testApp(t)
	err := a.runCmd(context.Background(), []string{"--accept", "--json", "-d", "3", "-c", "2", "--no-upload"})
	if err != nil {
		t.Fatal(err)
	}
	var r ookla.Result
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatalf("bad JSON: %v\n%s", err, out)
	}
	if r.Protocol != "tcp" || r.Server.ID != "4087" || r.Download == nil || r.Download.Mbps <= 0 || r.Upload != nil || r.Proxy != "none" {
		t.Fatalf("result = %+v", r)
	}
	if hits.Load() < 3 {
		t.Fatalf("server saw %d connections; expected probe, ping and transfer sockets", hits.Load())
	}
	if !a.settings.Accepted {
		t.Fatal("--accept must be remembered")
	}
	if h, _ := store.LoadHistory(a.dir); len(h) != 1 {
		t.Fatalf("history has %d entries", len(h))
	}
	out.Reset()
	if err := a.historyCmd([]string{"--json"}); err != nil || !strings.Contains(out.String(), `"4087"`) {
		t.Fatalf("history: %v\n%s", err, out)
	}
	out.Reset()
	a.historyCmd(nil)
	if !strings.Contains(out.String(), "Testville - Fake Net") || !strings.Contains(out.String(), "tcp") {
		t.Fatalf("history table:\n%s", out)
	}
	if err := a.historyCmd([]string{"--clear"}); err != nil {
		t.Fatal(err)
	}
	if h, _ := store.LoadHistory(a.dir); len(h) != 0 {
		t.Fatal("history not cleared")
	}
}

func TestRunSimpleOutputAndNoSave(t *testing.T) {
	addr, _ := fakeServer(t)
	fakeDirectory(t, addr)
	a, out, _ := testApp(t)
	a.settings.Accepted = true
	if err := a.runCmd(context.Background(), []string{"--simple", "--no-save", "--no-upload", "--no-download", "--protocol", "tcp", "-s", "4087"}); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	if !strings.Contains(s, "Ping:") || strings.Contains(s, "Download") || strings.Contains(s, "Upload") {
		t.Fatalf("latency-only output = %q", s)
	}
	if h, _ := store.LoadHistory(a.dir); len(h) != 0 {
		t.Fatal("--no-save wrote history")
	}
}

func TestRunNeedsAcceptWhenNotInteractive(t *testing.T) {
	a, _, _ := testApp(t)
	err := a.runCmd(context.Background(), []string{"--json"})
	if err == nil || !strings.Contains(err.Error(), "--accept") || !strings.Contains(err.Error(), "non-commercial") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunRejectsBadFlags(t *testing.T) {
	a, _, errb := testApp(t)
	a.settings.Accepted = true
	for _, args := range [][]string{
		{"--duration", "1"}, {"--duration", "99"}, {"--connections", "0"}, {"--connections", "40"},
		{"--protocol", "udp"}, {"--bogus"}, {"extra"}, {"--proxy", "ftp://x.example:1"},
	} {
		if err := a.runCmd(context.Background(), args); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
	_ = errb
}

func TestServersCommand(t *testing.T) {
	addr, _ := fakeServer(t)
	fakeDirectory(t, addr)
	a, out, _ := testApp(t)
	a.settings.Accepted = true
	if err := a.serversCmd(context.Background(), []string{"--ping"}); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{"4087", "42 km", "Testville - Fake Net", "tcp"} {
		if !strings.Contains(s, want) {
			t.Errorf("table missing %q:\n%s", want, s)
		}
	}
	out.Reset()
	if err := a.serversCmd(context.Background(), []string{"--json", "--search", "test"}); err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0]["id"] != "4087" {
		t.Fatalf("json: %v %s", err, out)
	}
}

// A CONNECT proxy that relays every connection, to check the TCP protocol
// really travels through the chosen proxy.
func connectProxy(t *testing.T) (addr string, tunnels *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	tunnels = new(atomic.Int32)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				req, err := http.ReadRequest(br)
				if err != nil || req.Method != http.MethodConnect {
					return
				}
				up, err := net.Dial("tcp", req.Host)
				if err != nil {
					return
				}
				defer up.Close()
				tunnels.Add(1)
				io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
				go io.Copy(up, br)
				io.Copy(c, up)
			}()
		}
	}()
	return ln.Addr().String(), tunnels
}

func TestTCPProtocolUsesTheChosenProxy(t *testing.T) {
	target, _ := fakeServer(t)
	paddr, tunnels := connectProxy(t)
	a, _, _ := testApp(t)
	a.settings.Proxy.Named["lab"] = "http://" + paddr
	o, err := a.engine("lab")
	if err != nil {
		t.Fatal(err)
	}
	o.Duration, o.Conns, o.Upload = 2*time.Second, 2, false
	res, err := ookla.RunServer(context.Background(), o, ookla.Server{ID: "1", Name: "x", Host: target}, "tcp")
	if err != nil {
		t.Fatal(err)
	}
	if tunnels.Load() < 3 {
		t.Fatalf("only %d tunnels; traffic bypassed the proxy", tunnels.Load())
	}
	if res.Proxy != "lab (http://"+paddr+")" {
		t.Fatalf("proxy label = %q", res.Proxy)
	}
}

func TestProxyCommands(t *testing.T) {
	a, out, errb := testApp(t)
	ctx := context.Background()
	if err := a.proxyCmd(ctx, []string{"add", "office", "socks5://alice:${PROXY_PASS}@proxy.example:1080"}); err != nil {
		t.Fatal(err)
	}
	if err := a.proxyCmd(ctx, []string{"add", "home", "http://alice:plain@proxy.example:3128"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errb.String(), "plain text") {
		t.Errorf("no warning about a stored password: %q", errb)
	}
	for _, bad := range [][]string{{"add", "none", "http://x.example:1"}, {"add", "x", "ftp://x.example:1"},
		{"add", "x"}, {"use", "ghost"}, {"rm", "ghost"}, {"bogus"}} {
		if err := a.proxyCmd(ctx, bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	if err := a.proxyCmd(ctx, []string{"use", "office"}); err != nil {
		t.Fatal(err)
	}
	if err := a.proxyCmd(ctx, []string{"bypass", "localhost, *.lan"}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	a.proxyCmd(ctx, []string{"list"})
	list := out.String()
	if !strings.Contains(list, "* office  office (socks5://proxy.example:1080)") || strings.Contains(list, "alice") || strings.Contains(list, "plain") {
		t.Fatalf("list leaks credentials or misses entries:\n%s", list)
	}
	if !strings.Contains(list, "*.lan") {
		t.Fatalf("bypass missing:\n%s", list)
	}
	saved, _ := store.LoadSettings(a.dir)
	if saved.Proxy.Default != "office" || saved.Proxy.Named["office"] == "" {
		t.Fatalf("not persisted: %+v", saved.Proxy)
	}
	if err := a.proxyCmd(ctx, []string{"rm", "office"}); err != nil || a.settings.Proxy.Default != "system" {
		t.Fatalf("rm: %v default=%q", err, a.settings.Proxy.Default)
	}
}

func TestConfigSet(t *testing.T) {
	a, out, _ := testApp(t)
	for _, kv := range [][]string{{"protocol", "tcp"}, {"duration", "15"}, {"connections", "8"}, {"unit", "MB/s"}, {"server", "4087"}} {
		if err := a.configCmd(append([]string{"set"}, kv...)); err != nil {
			t.Fatalf("%v: %v", kv, err)
		}
	}
	s, _ := store.LoadSettings(a.dir)
	if s.Protocol != "tcp" || s.DurationSec != 15 || s.Conns != 8 || s.Unit != "MBps" || s.Server != "4087" {
		t.Fatalf("saved = %+v", s)
	}
	for _, kv := range [][]string{{"protocol", "udp"}, {"duration", "2"}, {"connections", "99"}, {"server", "abc"}, {"unit", "furlongs"}, {"nope", "1"}} {
		if err := a.configCmd(append([]string{"set"}, kv...)); err == nil {
			t.Errorf("%v accepted", kv)
		}
	}
	out.Reset()
	a.configCmd(nil)
	if !strings.Contains(out.String(), "4087") {
		t.Fatalf("config output: %s", out)
	}
}

func TestFormatting(t *testing.T) {
	cases := []struct{ got, want string }{
		{speed(502.44, "mbps"), "502.4 Mbps"}, {speed(64.8, "mbps"), "64.80 Mbps"}, {speed(1234, "mbps"), "1.23 Gbps"},
		{speed(80, "MBps"), "10.00 MB/s"}, {ms(12.34), "12.3 ms"}, {ms(123.4), "123 ms"},
		{bytesText(0), "0 B"}, {bytesText(1536), "1.5 KiB"}, {trunc("abcdef", 4), "abc…"}, {trunc("ab", 4), "ab"},
		{meter(0.5, 4, false), "██  "}, {meter(1, 3, true), "###"}, {meter(2, 3, true), "###"}, {meter(-1, 3, true), "---"},
		{spark([]float64{0, 5, 10}, 3, true), " =#"}, {spark(nil, 3, true), "   "},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
	if got := spark([]float64{1, 2, 3, 4, 5, 6}, 3, false); len([]rune(got)) != 3 {
		t.Errorf("spark width = %q", got)
	}
}

func TestUsageAndVersion(t *testing.T) {
	if !strings.Contains(usage, "--protocol") || !strings.Contains(usage, "socks5h://") {
		t.Fatal("usage text lost flags")
	}
	if code := run(context.Background(), []string{"version"}); code != 0 {
		t.Fatal("version failed")
	}
	if code := run(context.Background(), []string{"nonsense"}); code != 2 {
		t.Fatalf("unknown command exit = %d", code)
	}
}
