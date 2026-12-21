package proxy

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

type step struct {
	want, reply string
}

func serveSOCKS(l net.Listener, steps []step) error {
	conn, err := l.Accept()
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	for i, s := range steps {
		b := make([]byte, len(s.want))
		if _, err := io.ReadFull(conn, b); err != nil {
			return err
		}
		if string(b) != s.want {
			return fmt.Errorf("invalid handshake at step %d", i)
		}
		if _, err := io.WriteString(conn, s.reply); err != nil {
			return err
		}
	}
	req, err := http.ReadRequest(bufio.NewReader(conn))
	if err != nil {
		return err
	}
	defer req.Body.Close()
	if req.URL.IsAbs() || req.URL.Path != "/file" || req.Header.Get("Proxy-Authorization") != "" {
		return errors.New("invalid request inside tunnel")
	}
	_, err = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok")
	return err
}

func TestSOCKS(t *testing.T) {
	t.Setenv("SOCKS_PASSWORD", "p:@#")
	const (
		granted4 = "\x00\x5a\x00\x00\x00\x00\x00\x00"
		granted5 = "\x05\x00\x00\x01\x00\x00\x00\x00\x00\x00"
		ipv6     = "\x20\x01\x0d\xb8" + "\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x01"
	)
	noAuth := step{"\x05\x01\x00", "\x05\x00"}
	for _, tc := range []struct {
		proxy, target string
		steps         []step
	}{
		{"socks4://", "192.0.2.1:8080", []step{
			{"\x04\x01\x1f\x90\xc0\x00\x02\x01\x00", granted4},
		}},
		{"socks4a://alice@", "file.invalid", []step{
			{"\x04\x01\x00\x50\x00\x00\x00\x01alice\x00file.invalid\x00", granted4},
		}},
		{"socks5://", "192.0.2.1:8080", []step{
			noAuth,
			{"\x05\x01\x00\x01\xc0\x00\x02\x01\x1f\x90", granted5},
		}},
		{"socks5h://", "[2001:db8::1]", []step{
			noAuth,
			{"\x05\x01\x00\x04" + ipv6 + "\x00\x50", "\x05\x00\x00\x04" + ipv6 + "\x00\x00"},
		}},
		{"socks5://alice:${SOCKS_PASSWORD}@", "file.invalid", []step{
			{"\x05\x01\x02", "\x05\x02"},
			{"\x01\x05alice\x04p:@#", "\x01\x00"},
			{"\x05\x01\x00\x03\x0cfile.invalid\x00\x50", "\x05\x00\x00\x03\x03abc\x00\x00"},
		}},
	} {
		t.Run(strings.Split(tc.proxy, ":")[0]+"/"+tc.target, func(t *testing.T) {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			result := make(chan error, 1)
			go func() { result <- serveSOCKS(l, tc.steps) }()
			c := clientFor(t, Config{}, tc.proxy+l.Addr().String())
			if got := doRequest(t, c, "http://"+tc.target+"/file", nil); got != "ok" {
				t.Error("did not receive tunneled response")
			}
			if err := <-result; err != nil {
				t.Fatal(err)
			}
		})
	}
}

type scriptedConn struct {
	io.Reader
	io.Writer
}

func TestSOCKSErrors(t *testing.T) {
	for _, tc := range []struct{ scheme, target, reply string }{
		{"socks4", "192.0.2.1", "\x00\x5b\x00\x00\x00\x00\x00\x00"},
		{"socks4", "::1", ""},
		{"socks4a", "file.invalid", "\x00"},
		{"socks5", "file.invalid", "\x05\xff"},
		{"socks5", "file.invalid", "\x05\x00"},
		{"socks5", "file.invalid", "\x05\x02\x01\x01"},
		{"socks5", "file.invalid", "\x05\x02\x01\x00\x05\x05\x00\x01"},
		{"socks5", "file.invalid", "\x05\x02\x01\x00\x05\x00\x00\xff"},
		{"socks5", "file.invalid", "\x05\x02\x01\x00\x05\x00\x00\x01\x00"},
	} {
		user := "user@"
		if tc.scheme == "socks5" {
			user = "user:secret@"
		}
		u, err := parseProxy(tc.scheme + "://" + user + "proxy.test")
		if err != nil || u.Host != "proxy.test:1080" {
			t.Fatal("invalid default SOCKS port")
		}
		rw := scriptedConn{strings.NewReader(tc.reply), &bytes.Buffer{}}
		if tc.scheme == "socks5" {
			err = connect5(rw, u.User, tc.target, 443)
		} else {
			err = connect4(t.Context(), rw, u, tc.target, 443)
		}
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: expected a safe handshake error", tc.scheme)
		}
	}
}

func TestCancelStalledSOCKS(t *testing.T) {
	l, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.SetDeadline(time.Now().Add(3 * time.Second))
	u, err := parseProxy("socks5://" + l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := socksDialer(u)(ctx, "tcp", "example.invalid:443")
		result <- err
	}()
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.CopyN(io.Discard, conn, 3); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("unexpected dial error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SOCKS handshake ignored cancellation")
	}
	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Errorf("connection not closed: %v", err)
	}
}
