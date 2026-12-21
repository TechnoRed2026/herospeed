package ookla

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Endpoints are variables so tests can point them at local servers.
var (
	DirectoryURL = "https://www.speedtest.net/api/js/servers"
	ConfigURL    = "https://www.speedtest.net/speedtest-config.php"
)

// AllowLocalHosts disables the public-address checks on directory entries. It
// exists so tests can point the directory at servers on 127.0.0.1.
var AllowLocalHosts = false

// Client wraps an http.Client so directory and HTTP-protocol requests never
// follow redirects to unlisted hosts and never carry cookies.
type Client struct{ hc *http.Client }

// NewClient preserves the caller's transport (proxy and TLS settings).
func NewClient(c *http.Client) *Client {
	if c == nil {
		c = http.DefaultClient
	}
	return &Client{&http.Client{
		Transport: c.Transport,
		Timeout:   c.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

func (c *Client) do(req *http.Request) (*http.Response, error) {
	if c == nil {
		c = NewClient(nil)
	}
	return c.hc.Do(req)
}

var (
	serverIDPattern = regexp.MustCompile(`^[1-9][0-9]{0,9}$`)
	dnsName         = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
)

// cleanHostPort validates a directory "host:port" entry. Names must be public
// DNS names or public IP literals, and ports must be unprivileged or 80/443.
func cleanHostPort(raw string) (string, bool) {
	host, portText, err := net.SplitHostPort(strings.TrimSpace(raw))
	if err != nil {
		return "", false
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 || (port < 1024 && port != 80 && port != 443) {
		return "", false
	}
	host = strings.ToLower(host)
	if AllowLocalHosts {
		return net.JoinHostPort(host, portText), true
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() ||
			ip.IsMulticast() || ip.IsLinkLocalMulticast() || ip.Zone() != "" {
			return "", false
		}
		return net.JoinHostPort(ip.String(), portText), true
	}
	if len(host) > 253 || !dnsName.MatchString(host) ||
		strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".home.arpa") {
		return "", false
	}
	return net.JoinHostPort(host, portText), true
}

// httpBase turns a directory URL into the HTTPS base used by the HTTP
// protocol. Only the known legacy upload endpoints are accepted.
func httpBase(raw, host string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" ||
		(u.Path != "/speedtest/upload.php" && u.Path != "/upload.php") {
		return ""
	}
	authority := u.Host
	if host != "" {
		// The legacy URL can name an HTTP-only alias; the host field names
		// the endpoint covered by the server certificate.
		if strings.ContainsAny(host, "/@?#\\") {
			return ""
		}
		authority = host
	}
	h, p, err := net.SplitHostPort(authority)
	if err != nil {
		h, p = authority, ""
	}
	h = strings.ToLower(h)
	if len(h) > 253 || !dnsName.MatchString(h) || net.ParseIP(h) != nil ||
		strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") ||
		strings.HasSuffix(h, ".internal") || strings.HasSuffix(h, ".home.arpa") {
		return ""
	}
	switch p {
	case "", "443", "8080", "8443":
	default:
		return ""
	}
	if p != "" {
		h = net.JoinHostPort(h, p)
	}
	return "https://" + h + strings.TrimSuffix(u.Path, "upload.php")
}

func clean(s string, max int) string {
	s = strings.TrimSpace(s)
	if strings.IndexFunc(s, unicode.IsControl) != -1 {
		return ""
	}
	if r := []rune(s); len(r) > max {
		s = string(r[:max])
	}
	return s
}

// Servers asks Ookla's directory for test servers near the caller (or near the
// proxy exit, when a proxy is in use) in proximity order. A non-empty search
// matches names, sponsors and countries.
func Servers(ctx context.Context, c *Client, limit int, search string) ([]Server, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	q := url.Values{"engine": {"js"}, "https_functional": {"true"}, "limit": {strconv.Itoa(limit)}}
	if s := strings.TrimSpace(search); s != "" {
		q.Set("search", s)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, DirectoryURL+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.do(req)
	if err != nil {
		return nil, fmt.Errorf("Ookla directory: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Ookla directory: HTTP %d", resp.StatusCode)
	}
	const maxDirectory = 512 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDirectory+1))
	if err != nil {
		return nil, fmt.Errorf("Ookla directory: %w", err)
	}
	if len(data) > maxDirectory {
		return nil, errors.New("Ookla directory too large")
	}
	var entries []struct {
		ID       json.RawMessage `json:"id"`
		Name     string          `json:"name"`
		Sponsor  string          `json:"sponsor"`
		Country  string          `json:"country"`
		URL      string          `json:"url"`
		Host     string          `json:"host"`
		Distance json.Number     `json:"distance"`
	}
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("Ookla directory: %w", err)
	}
	var out []Server
	seen := map[string]bool{}
	for _, e := range entries {
		id := strings.Trim(string(e.ID), `"`)
		if !serverIDPattern.MatchString(id) || seen[id] {
			continue
		}
		s := Server{ID: id, Name: clean(e.Name, 80), Sponsor: clean(e.Sponsor, 80), Country: clean(e.Country, 60)}
		if s.Name == "" && s.Sponsor == "" {
			continue
		}
		s.Host, _ = cleanHostPort(e.Host)
		s.base = httpBase(e.URL, e.Host)
		if s.Host == "" && s.base == "" {
			continue
		}
		if d, err := e.Distance.Float64(); err == nil && d >= 0 && d < 40000 {
			s.Distance = d
		}
		seen[id] = true
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, errors.New("no usable servers in the Ookla directory")
	}
	return out, nil
}

// ClientInfo returns the caller's public IP and ISP as Ookla sees them. It is
// best effort: failures return empty strings.
func ClientInfo(ctx context.Context, c *Client) (ip, isp string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ConfigURL, nil)
	if err != nil {
		return "", ""
	}
	resp, err := c.do(req)
	if err != nil {
		return "", ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", ""
	}
	var doc struct {
		Client struct {
			IP  string `xml:"ip,attr"`
			ISP string `xml:"isp,attr"`
		} `xml:"client"`
	}
	if xml.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&doc) != nil {
		return "", ""
	}
	if a, err := netip.ParseAddr(strings.TrimSpace(doc.Client.IP)); err == nil && a.Zone() == "" {
		ip = a.String()
	}
	return ip, clean(doc.Client.ISP, 80)
}
