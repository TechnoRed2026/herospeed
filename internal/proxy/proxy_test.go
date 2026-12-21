package proxy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func doRequest(t *testing.T, c *http.Client, target string, headers http.Header) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	if headers != nil {
		req.Header = headers
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestForwardProxy(t *testing.T) {
	const pass = "p/@:?# !%&"
	t.Setenv("HTTP_TEST_PASS", pass)
	for _, protocol := range []string{"http", "https"} {
		t.Run(protocol, func(t *testing.T) {
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.String() != "http://download.invalid/file" {
					t.Errorf("unexpected proxy request: %s", r.URL)
				}
				want := "Basic " + base64.StdEncoding.EncodeToString([]byte("user:"+pass))
				if r.Header.Get("Proxy-Authorization") != want || r.Header.Get("Authorization") != "Bearer origin" {
					t.Error("proxy auth incorrect or replaced origin auth")
				}
				io.WriteString(w, "proxied")
			}))
			if protocol == "https" {
				server.StartTLS()
			} else {
				server.Start()
			}
			defer server.Close()
			cfg := Config{Default: strings.Replace(server.URL, "://", "://user:env:HTTP_TEST_PASS@", 1)}
			c := clientFor(t, cfg, "")
			if protocol == "https" {
				roots := x509.NewCertPool()
				roots.AddCert(server.Certificate())
				c.Transport.(*routes).http.proxy.TLSClientConfig = &tls.Config{RootCAs: roots}
			}
			headers := http.Header{"Authorization": {"Bearer origin"}, "Proxy-Authorization": {"untrusted"}}
			if got := doRequest(t, c, "http://download.invalid/file", headers); got != "proxied" {
				t.Fatal("proxy not used")
			}
			if headers.Get("Proxy-Authorization") != "untrusted" {
				t.Error("mutated caller's request")
			}
		})
	}
}

func TestConnect(t *testing.T) {
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" {
			t.Error("proxy credentials reached the origin")
		}
		io.WriteString(w, "tunneled")
	}))
	defer origin.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Host != origin.Listener.Addr().String() ||
			r.Header.Get("Proxy-Authorization") != "Basic dTpw" {
			t.Error("unexpected CONNECT or credentials")
			w.WriteHeader(407)
			return
		}
		upstream, err := net.DialTimeout("tcp", origin.Listener.Addr().String(), 2*time.Second)
		if err != nil {
			t.Error(err)
			return
		}
		defer upstream.Close()
		tunnel, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer tunnel.Close()
		tunnel.SetDeadline(time.Now().Add(5 * time.Second))
		io.WriteString(tunnel, "HTTP/1.1 200 OK\r\n\r\n")
		go io.Copy(upstream, tunnel)
		io.Copy(tunnel, upstream)
	}))
	defer server.Close()
	c := clientFor(t, Config{}, strings.Replace(server.URL, "://", "://u:p@", 1))
	roots := x509.NewCertPool()
	roots.AddCert(origin.Certificate())
	c.Transport.(*routes).https.proxy.TLSClientConfig = &tls.Config{RootCAs: roots}
	if got := doRequest(t, c, origin.URL, nil); got != "tunneled" {
		t.Error("tunnel did not reach origin")
	}
	c.CloseIdleConnections()
}

func TestConnectRedaction(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		io.WriteString(conn, "HTTP/1.1 407 rejected secret\r\nContent-Length: 0\r\n\r\n")
	}))
	defer server.Close()
	c := clientFor(t, Config{}, strings.Replace(server.URL, "://", "://user:secret@", 1))
	_, err := c.Get("https://example.invalid")
	if err == nil || !strings.Contains(err.Error(), "407") || strings.Contains(err.Error(), "secret") {
		t.Error("CONNECT error should show status code but not the proxy's error text")
	}
}

func TestMalformedProxyResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		fmt.Fprintf(conn, "%s\r\n\r\n", r.Header.Get("Proxy-Authorization"))
	}))
	defer server.Close()
	c := clientFor(t, Config{}, strings.Replace(server.URL, "://", "://user:secret@", 1))
	_, err := c.Get("http://example.invalid")
	if err == nil || !strings.Contains(err.Error(), "redacted") ||
		strings.Contains(err.Error(), base64.StdEncoding.EncodeToString([]byte("user:secret"))) {
		t.Error("did not redact malformed proxy reply")
	}
}

func TestRedirects(t *testing.T) {
	headers := http.Header{
		"Authorization": {"Bearer private"}, "Cookie": {"session=private"}, "X-Api-Key": {"private"},
		"Proxy-Authorization": {"private"}, "Range": {"bytes=42-"},
	}
	check := func(r *http.Request, sameOrigin bool) {
		if r.Header.Get("Range") != "bytes=42-" || r.Header.Get("Proxy-Authorization") != "" {
			t.Error("lost range or leaked proxy auth")
		}
		for _, k := range []string{"Authorization", "Cookie", "X-Api-Key"} {
			if (r.Header.Get(k) != "") != sameOrigin {
				t.Errorf("wrong handling of %s at %s", k, r.URL.Path)
			}
		}
		if !sameOrigin && r.Referer() != "" {
			t.Error("cross-origin Referer exposed")
		}
	}
	var start, second *httptest.Server
	start = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		check(r, r.URL.Path != "/back")
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/same", 302)
		case "/same":
			http.Redirect(w, r, strings.Replace(second.URL, "://", "://user:pass@", 1), 302)
		case "/back":
			io.WriteString(w, "done")
		}
	}))
	defer start.Close()
	second = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		check(r, false)
		http.Redirect(w, r, start.URL+"/back", 302)
	}))
	defer second.Close()
	c := clientFor(t, Config{}, "none")
	if got := doRequest(t, c, start.URL+"/start", headers); got != "done" {
		t.Error("did not follow redirect chain")
	}
}

func TestRedirectPolicy(t *testing.T) {
	first, _ := http.NewRequest(http.MethodGet, "https://example.org/a", nil)
	for _, target := range []string{"https://dl.example.org", "http://example.org"} {
		next, _ := http.NewRequest(http.MethodGet, target, nil)
		next.Header["authorization"] = []string{"private"}
		next.Header.Set("Cookie", "private")
		if err := checkRedirect(next, []*http.Request{first}); err != nil || len(next.Header) != 0 {
			t.Error("sensitive headers survived a change of origin")
		}
	}
	if checkRedirect(first, make([]*http.Request, 10)) == nil {
		t.Error("missing redirect limit")
	}
}

func TestRedirectToBypassedHost(t *testing.T) {
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" || r.Header.Get("Authorization") != "" {
			t.Error("credentials leaked on bypass")
		}
		io.WriteString(w, "direct")
	}))
	defer direct.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "origin.invalid" || r.Header.Get("Proxy-Authorization") == "" {
			t.Error("incorrect initial route")
		}
		http.Redirect(w, r, direct.URL, 302)
	}))
	defer server.Close()
	cfg := Config{Default: strings.Replace(server.URL, "://", "://u:p@", 1), NoProxy: []string{"127.0.0.1"}}
	if doRequest(t, clientFor(t, cfg, ""), "http://origin.invalid", http.Header{"Authorization": {"private"}}) != "direct" {
		t.Error("redirect bypass ignored")
	}
}

func TestExitIP(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/error":
			http.Error(w, "secret", 407)
		case "/large":
			fmt.Fprint(w, "192.0.2.1", strings.Repeat(" ", 80))
		case "/bad":
			io.WriteString(w, "unexpected secret")
		case "/v6":
			io.WriteString(w, "2001:db8::1\n")
		default:
			io.WriteString(w, "192.0.2.1")
		}
	}))
	defer server.Close()
	c := clientFor(t, Config{}, server.URL)
	for path, ip := range map[string]string{"/": "192.0.2.1", "/v6": "2001:db8::1"} {
		got, err := testIP(t.Context(), c, "http://test.invalid"+path)
		if err != nil || !strings.Contains(got, ip) || !strings.Contains(got, "Latency: ") || !strings.HasSuffix(got, " ms") {
			t.Errorf("IP check = %q, %v", got, err)
		}
	}
	for _, path := range []string{"/error", "/bad", "/large"} {
		got, err := testIP(t.Context(), c, "http://test.invalid"+path)
		if got != "" || err == nil || strings.Contains(err.Error(), "secret") {
			t.Error("invalid IP response exposed")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := (Config{}).Test(ctx, "none"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled test returned %v", err)
	}
	if _, err := (Config{}).Test(ctx, "invalid"); err == nil {
		t.Error("invalid proxy accepted")
	}
}
