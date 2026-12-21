package ookla

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeOokla speaks the TCP protocol: HI, PING, DOWNLOAD n, UPLOAD n 0.
type fakeOokla struct {
	ln      net.Listener
	conns   atomic.Int32
	upBytes atomic.Int64
	hello   string
}

func newFakeOokla(t *testing.T) *fakeOokla {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeOokla{ln: ln, hello: "HELLO 2.9 (test)"}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			f.conns.Add(1)
			go f.serve(c)
		}
	}()
	return f
}

func (f *fakeOokla) addr() string { return f.ln.Addr().String() }

func (f *fakeOokla) serve(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	chunk := []byte(strings.Repeat("x", 64<<10))
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			return
		}
		switch fields[0] {
		case "HI":
			fmt.Fprintf(c, "%s\n", f.hello)
		case "PING":
			fmt.Fprintf(c, "PONG %d\n", time.Now().UnixMilli())
		case "DOWNLOAD":
			n, _ := strconv.Atoi(fields[1])
			for n > 0 {
				k := min(n, len(chunk))
				if _, err := c.Write(chunk[:k]); err != nil {
					return
				}
				n -= k
			}
		case "UPLOAD":
			n, _ := strconv.Atoi(fields[1])
			rest := n - len(line)
			if _, err := io.CopyN(io.Discard, br, int64(rest)); err != nil {
				return
			}
			f.upBytes.Add(int64(n))
			fmt.Fprintf(c, "OK %d %d\n", n, time.Now().UnixMilli())
		default:
			return
		}
	}
}

func testOpts(d time.Duration) Options {
	return Options{Duration: d, Conns: 2, Download: true, Upload: true, Pings: 4}
}

func TestTCPProtocolEndToEnd(t *testing.T) {
	f := newFakeOokla(t)
	srv := Server{ID: "1", Name: "Testville", Sponsor: "Fake Net", Host: f.addr()}
	res, err := RunServer(context.Background(), testOpts(1200*time.Millisecond), srv, "tcp")
	if err != nil {
		t.Fatal(err)
	}
	if res.Protocol != "tcp" || res.Download == nil || res.Upload == nil {
		t.Fatalf("result = %+v", res)
	}
	if res.Download.Mbps <= 0 || res.Upload.Mbps <= 0 || res.Download.PeakMbps < res.Download.Mbps {
		t.Fatalf("speeds = %+v / %+v", res.Download, res.Upload)
	}
	if res.Ping.Avg <= 0 || res.Ping.Min > res.Ping.Max {
		t.Fatalf("ping = %+v", res.Ping)
	}
	if f.upBytes.Load() == 0 {
		t.Fatal("server never received upload data")
	}
	// Every acknowledged byte the client counted must really have arrived.
	if res.Upload.Bytes > f.upBytes.Load() {
		t.Fatalf("client counted %d upload bytes but server received %d", res.Upload.Bytes, f.upBytes.Load())
	}
}

func TestTCPRejectsWrongProtocol(t *testing.T) {
	f := newFakeOokla(t)
	f.hello = "SSH-2.0-nope"
	c := &tcpConduit{host: f.addr(), dial: (&net.Dialer{}).DialContext}
	if _, err := c.latency(context.Background(), 2); err == nil {
		t.Fatal("accepted a server that did not say HELLO")
	}
}

func TestSkippedPhases(t *testing.T) {
	f := newFakeOokla(t)
	o := testOpts(time.Second)
	o.Upload = false
	res, err := RunServer(context.Background(), o, Server{ID: "1", Name: "x", Host: f.addr()}, "tcp")
	if err != nil {
		t.Fatal(err)
	}
	if res.Download == nil || res.Upload != nil {
		t.Fatalf("download=%v upload=%v", res.Download, res.Upload)
	}
}

func TestCancelStopsPromptly(t *testing.T) {
	f := newFakeOokla(t)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); cancel() }()
	start := time.Now()
	_, err := RunServer(ctx, testOpts(20*time.Second), Server{ID: "1", Name: "x", Host: f.addr()}, "tcp")
	if err == nil || time.Since(start) > 4*time.Second {
		t.Fatalf("err=%v after %v", err, time.Since(start))
	}
}

func fakeHTTP(t *testing.T) *httptest.Server {
	t.Helper()
	body := []byte(strings.Repeat("y", 1<<20))
	mux := http.NewServeMux()
	mux.HandleFunc("/speedtest/latency.txt", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("test=test\n"))
	})
	mux.HandleFunc("/speedtest/random2000x2000.jpg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(body)
	})
	mux.HandleFunc("/speedtest/upload.php", func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Write([]byte("size=1"))
	})
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func TestHTTPProtocolEndToEnd(t *testing.T) {
	s := fakeHTTP(t)
	o := testOpts(1200 * time.Millisecond)
	o.Client = NewClient(nil)
	srv := Server{ID: "2", Name: "Httpton", base: s.URL + "/speedtest/"}
	res, err := RunServer(context.Background(), o, srv, "http")
	if err != nil {
		t.Fatal(err)
	}
	if res.Protocol != "http" || res.Download.Mbps <= 0 || res.Upload.Mbps <= 0 || res.Ping.Avg <= 0 {
		t.Fatalf("result = %+v", res)
	}
}

func TestAutoFallsBackToHTTP(t *testing.T) {
	s := fakeHTTP(t)
	// A closed port: TCP fails, HTTP works.
	dead, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := dead.Addr().String()
	dead.Close()
	o := testOpts(time.Second)
	o.Client = NewClient(nil)
	srv := Server{ID: "3", Name: "Both", Host: addr, base: s.URL + "/speedtest/"}
	probes := ProbeServers(context.Background(), o, []Server{srv}, 2)
	best, err := Pick(probes)
	if err != nil || best.Protocol != "http" {
		t.Fatalf("pick = %+v, %v", best, err)
	}
	o.Protocol = "tcp"
	if _, err := Pick(ProbeServers(context.Background(), o, []Server{srv}, 2)); err == nil {
		t.Fatal("tcp-only mode must not fall back to http")
	}
}

func TestPickChoosesLowestLatency(t *testing.T) {
	fast, slow := newFakeOokla(t), newFakeOokla(t)
	o := testOpts(time.Second)
	// Delay replies on the slow server by wrapping its dial.
	o.Dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		c, err := (&net.Dialer{}).DialContext(ctx, network, address)
		if err == nil && address == slow.addr() {
			return &lagConn{Conn: c, lag: 25 * time.Millisecond}, nil
		}
		return c, err
	}
	probes := ProbeServers(context.Background(), o, []Server{
		{ID: "10", Name: "Slow", Host: slow.addr()}, {ID: "11", Name: "Fast", Host: fast.addr()}}, 3)
	best, err := Pick(probes)
	if err != nil || best.Server.ID != "11" {
		t.Fatalf("pick = %+v, %v", best.Server, err)
	}
}

type lagConn struct {
	net.Conn
	lag time.Duration
}

func (l *lagConn) Read(p []byte) (int, error) {
	n, err := l.Conn.Read(p)
	time.Sleep(l.lag)
	return n, err
}

func TestSummarizeDiscardsWarmup(t *testing.T) {
	// 10 s phase: 1 MB/s for the first 2 s (ramp-up), then 10 MB/s.
	var s []sample
	var b int64
	for i := 0; i <= 100; i++ {
		tm := time.Duration(i) * 100 * time.Millisecond
		s = append(s, sample{tm, b})
		if i < 20 {
			b += 100_000
		} else {
			b += 1_000_000
		}
	}
	got := summarize(s, 10*time.Second)
	if got.Mbps < 79 || got.Mbps > 81 {
		t.Fatalf("Mbps = %.1f, want about 80", got.Mbps)
	}
	if got.PeakMbps < 79 || got.PeakMbps > 81 {
		t.Fatalf("peak = %.1f", got.PeakMbps)
	}
	if len(got.Series) != 20 || got.Series[0] > 9 || got.Series[19] < 79 {
		t.Fatalf("series = %v", got.Series)
	}
	if s := summarize(nil, time.Second); s.Mbps != 0 {
		t.Fatal("empty samples must give zero")
	}
}

func TestLatencyStats(t *testing.T) {
	l := latency([]float64{10, 20, 10, 20})
	if l.Min != 10 || l.Max != 20 || l.Avg != 15 || l.Jitter != 10 {
		t.Fatalf("%+v", l)
	}
}

func TestCleanHostPort(t *testing.T) {
	good := map[string]string{
		"speed.example.net:8080": "speed.example.net:8080",
		"SPEED.Example.NET:5060": "speed.example.net:5060",
		"203.0.113.9:8080":       "203.0.113.9:8080",
	}
	for in, want := range good {
		if got, ok := cleanHostPort(in); !ok || got != want {
			t.Errorf("cleanHostPort(%q) = %q, %v", in, got, ok)
		}
	}
	for _, bad := range []string{"", "nohost", "127.0.0.1:8080", "10.0.0.5:8080", "192.168.1.1:8080",
		"[::1]:8080", "localhost:8080", "a.local:8080", "x.internal:8080", "speed.example.net:22",
		"speed.example.net:0", "speed.example.net:99999", "evil.com@x.example.net:8080", "a b.example.net:8080"} {
		if got, ok := cleanHostPort(bad); ok {
			t.Errorf("cleanHostPort(%q) accepted as %q", bad, got)
		}
	}
}

func TestDirectoryParsing(t *testing.T) {
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		w.Write([]byte(`[
		 {"id":"4087","name":"Frankfurt","sponsor":"Example Net","country":"Germany","host":"fra.example.net:8080","url":"http://fra.example.net:8080/speedtest/upload.php","distance":12.5},
		 {"id":21569,"name":"Amsterdam","sponsor":"Sample Telecom","country":"Netherlands","host":"ams.example.net:8080","url":"https://ams.example.net:8080/speedtest/upload.php","distance":360},
		 {"id":"1","name":"Evil","sponsor":"Loop","host":"127.0.0.1:8080","url":"https://127.0.0.1/speedtest/upload.php"},
		 {"id":"bad id","name":"Bad","host":"x.example.net:8080"},
		 {"id":"4087","name":"Duplicate","host":"dup.example.net:8080"},
		 {"id":"77","name":"TCP only","host":"tcp.example.net:8080","url":"http://tcp.example.net/other.php"}
		]`))
	}))
	defer srv.Close()
	old := DirectoryURL
	DirectoryURL = srv.URL
	defer func() { DirectoryURL = old }()
	got, err := Servers(context.Background(), NewClient(nil), 10, "frank")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d servers: %+v", len(got), got)
	}
	if got[0].ID != "4087" || got[0].Host != "fra.example.net:8080" || got[0].base != "https://fra.example.net:8080/speedtest/" || got[0].Distance != 12.5 {
		t.Fatalf("first = %+v", got[0])
	}
	if got[1].ID != "21569" || got[2].ID != "77" || got[2].base != "" {
		t.Fatalf("rest = %+v", got[1:])
	}
	if !strings.Contains(gotQuery, "search=frank") || !strings.Contains(gotQuery, "limit=10") {
		t.Fatalf("query = %q", gotQuery)
	}
}

func TestClientInfo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<?xml version="1.0"?><settings><client ip="203.0.113.7" lat="1" lon="2" isp="Example ISP"/></settings>`))
	}))
	defer srv.Close()
	old := ConfigURL
	ConfigURL = srv.URL
	defer func() { ConfigURL = old }()
	ip, isp := ClientInfo(context.Background(), NewClient(nil))
	if ip != "203.0.113.7" || isp != "Example ISP" {
		t.Fatalf("ip=%q isp=%q", ip, isp)
	}
}

// Tests must never reach the real directory.
func TestMain(m *testing.M) {
	DirectoryURL, ConfigURL = "http://127.0.0.1:1/", "http://127.0.0.1:1/"
	os.Exit(m.Run())
}
