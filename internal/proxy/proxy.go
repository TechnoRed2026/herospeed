// Package proxy builds HTTP clients and raw TCP dialers that honour a proxy choice.
package proxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Config accepts "system" (the default), "none", a proxy URL, or a key
// in Named. Use e.g. socks5://alice:${PROXY_PASS}@proxy.example:1080 to
// keep the password out of the config file. Named values are proxy URLs.
type Config struct {
	Default string            `json:"default"`
	Named   map[string]string `json:"named"`
	NoProxy []string          `json:"no_proxy"`
}

const connectTimeout = 15 * time.Second

// Client snapshots the configuration and environment. An empty override
// inherits Default. Callers must bound each request with a context.
func (c Config) Client(override string) (*http.Client, error) {
	r, err := c.routes(override)
	if err != nil {
		return nil, err
	}
	return &http.Client{Transport: r, CheckRedirect: checkRedirect}, nil
}

func (c Config) routes(override string) (*routes, error) {
	choice := strings.TrimSpace(override)
	if choice == "" {
		choice = strings.TrimSpace(c.Default)
	}
	r := &routes{direct: newTransport(), bypass: parseBypass(c.NoProxy)}
	switch strings.ToLower(choice) {
	case "none":
	case "", "system":
		if err := r.system(); err != nil {
			return nil, err
		}
	default:
		if name, ok := c.Named[choice]; ok {
			choice = strings.TrimSpace(name)
		} else if !strings.Contains(choice, "://") {
			return nil, errors.New("unknown proxy name; use a configured name or a proxy URL")
		}
		t, err := proxyTransport(choice)
		if err != nil {
			return nil, err
		}
		r.http.proxy, r.https.proxy = t, t
	}
	return r, nil
}

func newTransport() *http.Transport {
	return &http.Transport{
		DialContext:           (&net.Dialer{Timeout: connectTimeout, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
}

func proxyTransport(raw string) (*http.Transport, error) {
	u, err := parseProxy(raw)
	if err != nil {
		return nil, err
	}
	t := newTransport()
	switch u.Scheme {
	case "http", "https":
		t.Proxy = http.ProxyURL(u)
		t.OnProxyConnectResponse = func(_ context.Context, _ *url.URL, _ *http.Request, resp *http.Response) error {
			// A proxy's status text may echo credentials.
			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("proxy CONNECT failed (HTTP %d)", resp.StatusCode)
			}
			return nil
		}
	default:
		t.DialContext = socksDialer(u)
	}
	return t, nil
}

var envName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z_0-9]*$`)

func parseProxy(raw string) (*url.URL, error) {
	// Parse the authority before injecting a secret: '@', ':' or '/' in
	// an environment value must never change where we send credentials.
	raw = strings.NewReplacer("{", "%7B", "}", "%7D").Replace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || strings.ContainsAny(u.Hostname(), "[]{}<>|\\^`\" ") || strings.HasSuffix(u.Host, ":") ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") {
		return nil, errors.New("invalid proxy URL; expected scheme://[user:password@]host[:port]")
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return nil, errors.New("invalid proxy port")
		}
	}
	switch u.Scheme {
	case "http", "https":
	case "socks4", "socks4a", "socks5", "socks5h":
		if u.Port() == "" {
			u.Host = net.JoinHostPort(u.Hostname(), "1080")
		}
	default:
		return nil, errors.New("unsupported proxy scheme; use HTTP, HTTPS, SOCKS4, SOCKS4a or SOCKS5")
	}
	if u.User == nil {
		return u, nil
	}
	user := u.User.Username()
	pass, hasPassword := u.User.Password()
	if user == "" || strings.ContainsRune(user, 0) {
		return nil, errors.New("invalid proxy username")
	}
	if strings.HasPrefix(u.Scheme, "socks4") && hasPassword {
		return nil, errors.New("SOCKS4 supports a user ID only; use SOCKS5 for passwords")
	}
	if strings.HasPrefix(pass, "${") || strings.HasPrefix(pass, "env:") {
		name := strings.TrimPrefix(pass, "env:")
		if strings.HasPrefix(pass, "${") {
			name = strings.TrimSuffix(pass[2:], "}")
			if !strings.HasSuffix(pass, "}") {
				return nil, errors.New("invalid proxy password reference")
			}
		}
		if !envName.MatchString(name) {
			return nil, errors.New("invalid proxy password reference")
		}
		pass = os.Getenv(name)
		if pass == "" {
			return nil, errors.New("proxy password environment variable is unset or empty")
		}
		u.User = url.UserPassword(user, pass)
	}
	if strings.HasPrefix(u.Scheme, "socks5") && (len(user) > 255 || len(pass) == 0 || len(pass) > 255) {
		return nil, errors.New("SOCKS5 username and password must each be 1-255 bytes")
	}
	return u, nil
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	// net/http copies the first request's headers on every hop. Once a
	// chain leaves its origin, do not restore credentials on later hops.
	for _, prev := range via {
		if !strings.EqualFold(prev.URL.Host, req.URL.Host) || prev.URL.Scheme != req.URL.Scheme {
			req.URL.User = nil
			for key := range req.Header {
				switch http.CanonicalHeaderKey(key) {
				case "Accept", "Accept-Encoding", "Accept-Language", "User-Agent",
					"Range", "If-Range", "If-None-Match", "If-Modified-Since", "Content-Type":
				default:
					delete(req.Header, key)
				}
			}
			break
		}
	}
	return nil
}

// Test reports the observed exit IP and total HTTPS round-trip time, including
// setup. No response body or untrusted network error is included in failures.
func (c Config) Test(ctx context.Context, override string) (string, error) {
	client, err := c.Client(override)
	if err != nil {
		return "", err
	}
	defer client.CloseIdleConnections()
	return testIP(ctx, client, "https://api64.ipify.org")
}

func testIP(ctx context.Context, client *http.Client, endpoint string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", errors.New("invalid IP check URL")
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("exit IP check failed; check proxy address, authentication and TLS")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("exit IP check failed (HTTP %d)", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 65))
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	ip, parseErr := netip.ParseAddr(strings.TrimSpace(string(body)))
	if err != nil || len(body) > 64 || parseErr != nil || ip.Zone() != "" {
		return "", errors.New("exit IP check returned an invalid address")
	}
	return fmt.Sprintf("Exit IP: %s | Latency: %d ms", ip, time.Since(start).Milliseconds()), nil
}
