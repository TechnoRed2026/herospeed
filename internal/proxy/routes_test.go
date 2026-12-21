package proxy

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func clientFor(t *testing.T, cfg Config, override string) *http.Client {
	t.Helper()
	client, err := cfg.Client(override)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.CloseIdleConnections)
	return client
}

func checkRoute(t *testing.T, client *http.Client, target, want string) {
	t.Helper()
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	r := client.Transport.(*routes)
	tr := r.transport(u)
	if client.Timeout != 0 || tr.DialContext == nil || tr.TLSHandshakeTimeout <= 0 || tr.ResponseHeaderTimeout <= 0 {
		t.Fatal("unexpected client or transport timeouts")
	}
	got := "direct"
	if tr != r.direct {
		got = "socks"
		if tr.Proxy != nil {
			p, err := tr.Proxy(&http.Request{URL: u})
			if err != nil {
				t.Fatal(err)
			}
			got = p.Scheme + "://" + p.Host
		}
	}
	if got != want {
		t.Errorf("route for %s = %s, want %s", target, got, want)
	}
}

func TestConfig(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://system.invalid:3128")
	t.Setenv("HTTPS_PROXY", "http://system.invalid:3128")
	t.Setenv("NO_PROXY", "*")
	t.Setenv("REQUEST_METHOD", "")
	t.Setenv("TEST_PROXY_PASSWORD", "p@ss/%#? &:")
	var cfg Config
	if err := json.Unmarshal([]byte(`{
		"default":"home",
		"named":{"home":"https://user:${TEST_PROXY_PASSWORD}@home.invalid:443"},
		"no_proxy":["*.internal", "10.0.0.0/8"]
	}`), &cfg); err != nil {
		t.Fatal(err)
	}
	c := clientFor(t, cfg, "")
	cfg.Named["home"] = "http://changed.invalid"
	cfg.NoProxy[0] = "*"
	t.Setenv("TEST_PROXY_PASSWORD", "changed")
	checkRoute(t, c, "http://example.test", "https://home.invalid:443")
	checkRoute(t, c, "https://example.test", "https://home.invalid:443")
	checkRoute(t, c, "https://host.internal", "direct")
	checkRoute(t, c, "http://10.2.3.4", "direct")
	p, _ := c.Transport.(*routes).https.proxy.Proxy(nil)
	if pass, ok := p.User.Password(); !ok || pass != "p@ss/%#? &:" {
		t.Fatal("password was modified or re-read")
	}
	cfg.NoProxy = nil
	checkRoute(t, clientFor(t, cfg, "home"), "https://example.test", "http://changed.invalid")
	checkRoute(t, clientFor(t, cfg, "none"), "https://example.test", "direct")
	checkRoute(t, clientFor(t, cfg, "system"), "https://example.test", "direct")
	checkRoute(t, clientFor(t, cfg, "socks5://host:1234"), "https://example.test", "socks")
}

func TestSystem(t *testing.T) {
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "REQUEST_METHOD"} {
		t.Setenv(k, "")
		t.Setenv(strings.ToLower(k), "")
	}
	t.Setenv("http_proxy", "proxy.invalid:3128")
	t.Setenv("ALL_PROXY", "socks5://all.invalid")
	t.Setenv("no_proxy", "test.local,192.0.2.0/24")
	c := clientFor(t, Config{NoProxy: []string{"example.org:443"}}, "")
	checkRoute(t, c, "http://service.test", "http://proxy.invalid:3128")
	checkRoute(t, c, "https://service.test", "socks")
	for _, u := range []string{"http://test.local", "https://sub.test.local", "http://192.0.2.10",
		"http://localhost", "http://127.0.0.1:8080", "https://[::1]", "https://example.org"} {
		checkRoute(t, c, u, "direct")
	}
	t.Setenv("HTTPS_PROXY", "https://proxy.invalid")
	checkRoute(t, clientFor(t, Config{}, ""), "https://service.test", "https://proxy.invalid")
	checkRoute(t, c, "https://service.test", "socks")
	t.Setenv("REQUEST_METHOD", "GET")
	if _, err := (Config{}).Client(""); err == nil {
		t.Fatal("trusted HTTP_PROXY under CGI")
	}
	t.Setenv("REQUEST_METHOD", "")
	t.Setenv("HTTPS_PROXY", "ftp://u:secret@invalid")
	if _, err := (Config{}).Client(""); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal("invalid environment proxy not safely rejected")
	}
	checkRoute(t, clientFor(t, Config{}, "none"), "https://service.test", "direct")
}

func TestWindowsSettings(t *testing.T) {
	const byScheme = "http=plain:80; HTTPS = ssl:3128; socks=backup:1080"
	for _, tc := range []struct{ scheme, raw, want string }{
		{"http", byScheme, "plain:80"}, {"https", byScheme, "ssl:3128"},
		{"https", "http=plain:80", ""}, {"https", "host:90", "host:90"},
		{"https", "http=plain:80;socks=other:88", "socks4://other:88"},
		{"http", "socks=socks5://other:1080", "socks5://other:1080"},
	} {
		if got := windowsServer(tc.scheme, tc.raw); got != tc.want {
			t.Errorf("windowsServer(%q, %q) = %q, want %q", tc.scheme, tc.raw, got, tc.want)
		}
	}
	r, err := systemRoute("https", "", byScheme, "<local>;*.work;10.*")
	if err != nil {
		t.Fatal(err)
	}
	c := &http.Client{Transport: &routes{direct: newTransport(), https: r}}
	checkRoute(t, c, "https://app", "direct")
	checkRoute(t, c, "https://app.work", "direct")
	checkRoute(t, c, "https://10.0.0.5", "direct")
	checkRoute(t, c, "https://example.test", "http://ssl:3128")
}

func TestNoProxy(t *testing.T) {
	c := clientFor(t, Config{
		Default: "socks4a://proxy.test",
		NoProxy: []string{"example.org, .sub.test; *.dev.test", "only.test:443", "[::1]:8080",
			"2001:db8::/32", "10.2.0.0/16", "192.0.2.1", "127.0.0.1:90"},
	}, "")
	for _, target := range []string{
		"http://EXAMPLE.ORG.", "https://a.example.org", "https://b.sub.test",
		"http://a.dev.test", "https://only.test", "http://only.test:443",
		"http://[::1]:8080", "https://[2001:db8::12]", "https://10.2.1.1",
		"http://192.0.2.1", "http://127.0.0.1:90",
	} {
		checkRoute(t, c, target, "direct")
	}
	for _, target := range []string{
		"http://badexample.org", "https://example.org.other", "https://sub.test",
		"https://dev.test", "http://only.test", "http://[::1]", "http://10.3.1.1", "http://127.0.0.1",
		"http://host.192.0.2.1",
	} {
		checkRoute(t, c, target, "socks")
	}
}

func TestRejectInvalidSettings(t *testing.T) {
	t.Setenv("TEST_PROXY_PASSWORD", "")
	for _, raw := range []string{
		"unknown-secret", "http://", "ftp://user:secret@host", "http://user:secret@host:bad",
		"http://user:secret@host:0", "https://host:65536", "http://host:", "http://:80",
		"http://user:secret@host/path", "http://user:secret@host?query", "https://host/#secret",
		"http://user:secret%gg@host", "https://user:${TEST_PROXY_PASSWORD}@host",
		"http://user:${secret key}@host", "http://user:${secret@host", "socks4://user:secret@host",
		"socks5://user@host", "socks5://:secret@host", "socks5://u:" + strings.Repeat("secret", 50) + "@host",
		"socks4://secret%00more@host", "socks5://unclosed[",
	} {
		_, err := (Config{Default: raw}).Client("")
		if err == nil {
			t.Errorf("invalid proxy accepted: %q", raw)
		} else if strings.Contains(err.Error(), "secret") {
			t.Error("configuration error disclosed credentials")
		}
	}
}
