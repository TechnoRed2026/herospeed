package proxy

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// fakeConnectProxy accepts one CONNECT and relays to the requested address.
func fakeConnectProxy(t *testing.T, status int, wantAuth string) (addr string, seen chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	seen = make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		br := bufio.NewReader(c)
		req, err := http.ReadRequest(br)
		if err != nil {
			return
		}
		seen <- req.Host + "|" + req.Header.Get("Proxy-Authorization")
		if status != 200 {
			c.Write([]byte("HTTP/1.1 407 Proxy Authentication Required\r\n\r\n"))
			return
		}
		up, err := net.Dial("tcp", req.Host)
		if err != nil {
			return
		}
		defer up.Close()
		c.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
		go io.Copy(up, br)
		io.Copy(c, up)
	}()
	return ln.Addr().String(), seen
}

func echoServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	return ln.Addr().String()
}

func TestDialerThroughHTTPConnect(t *testing.T) {
	target := echoServer(t)
	paddr, seen := fakeConnectProxy(t, 200, "")
	cfg := Config{Named: map[string]string{"p": "http://alice:secret@" + paddr}}
	dial, err := cfg.Dialer("p")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := dial(ctx, "tcp", target)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.Write([]byte("ping\n"))
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil || line != "ping\n" {
		t.Fatalf("echo = %q, %v", line, err)
	}
	got := <-seen
	if !strings.HasPrefix(got, target+"|Basic ") {
		t.Fatalf("proxy saw %q", got)
	}
}

func TestDialerRefusedDoesNotLeakCredentials(t *testing.T) {
	paddr, _ := fakeConnectProxy(t, 407, "")
	cfg := Config{}
	dial, err := cfg.Dialer("http://alice:hunter2@" + paddr)
	if err != nil {
		t.Fatal(err)
	}
	_, err = dial(context.Background(), "tcp", "speed.example.net:8080")
	if err == nil || strings.Contains(err.Error(), "hunter2") || !strings.Contains(err.Error(), "407") {
		t.Fatalf("error = %v", err)
	}
}

func TestDialerNoneIsDirect(t *testing.T) {
	target := echoServer(t)
	dial, err := Config{}.Dialer("none")
	if err != nil {
		t.Fatal(err)
	}
	conn, err := dial(context.Background(), "tcp", target)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
}

func TestDescribeHidesCredentials(t *testing.T) {
	c := Config{Named: map[string]string{"office": "socks5://alice:${PW}@proxy.example:1080"}}
	for in, want := range map[string]string{
		"":                            "system",
		"none":                        "none",
		"office":                      "office (socks5://proxy.example:1080)",
		"http://bob:pw@10.0.0.1:3128": "http://10.0.0.1:3128",
	} {
		if got := c.Describe(in); got != want {
			t.Errorf("Describe(%q) = %q, want %q", in, got, want)
		}
	}
}
