package proxy

import (
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"strings"
)

// Keep separate pools so a bypass or scheme change never reuses a tunnel.
type routes struct {
	direct      *http.Transport
	http, https route
	bypass      bypassList
}

type route struct {
	proxy  *http.Transport
	bypass bypassList
}

func (r *routes) transport(u *url.URL) *http.Transport {
	selected := r.http
	if u.Scheme == "https" {
		selected = r.https
	}
	if selected.proxy == nil || r.bypass.matches(u) || selected.bypass.matches(u) {
		return r.direct
	}
	return selected.proxy
}

func (r *routes) RoundTrip(req *http.Request) (*http.Response, error) {
	// Only the selected transport may supply hop-by-hop credentials.
	for key := range req.Header {
		if strings.EqualFold(key, "Proxy-Authorization") {
			req = req.Clone(req.Context())
			for k := range req.Header {
				if strings.EqualFold(k, "Proxy-Authorization") {
					delete(req.Header, k)
				}
			}
			break
		}
	}
	tr := r.transport(req.URL)
	resp, err := tr.RoundTrip(req)
	if err != nil && tr.Proxy != nil {
		p, _ := tr.Proxy(req)
		if p != nil && p.User != nil && echoesCredentials(err.Error(), p.User) {
			return nil, errors.New("proxy request failed (credentials redacted)")
		}
	}
	return resp, err
}

// A malformed HTTP status line can surface verbatim in a transport error.
func echoesCredentials(message string, user *url.Userinfo) bool {
	pass, _ := user.Password()
	basic := base64.StdEncoding.EncodeToString([]byte(user.Username() + ":" + pass))
	return strings.Contains(message, basic) || strings.Contains(message, user.String()) ||
		(pass != "" && strings.Contains(message, pass))
}

func (r *routes) CloseIdleConnections() {
	r.direct.CloseIdleConnections()
	if r.http.proxy != nil {
		r.http.proxy.CloseIdleConnections()
	}
	if r.https.proxy != nil && r.https.proxy != r.http.proxy {
		r.https.proxy.CloseIdleConnections()
	}
}

func env(key string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv(strings.ToLower(key)))
}

func (r *routes) system() error {
	httpProxy, httpsProxy, all := env("HTTP_PROXY"), env("HTTPS_PROXY"), env("ALL_PROXY")
	if httpProxy != "" && os.Getenv("REQUEST_METHOD") != "" {
		return errors.New("HTTP_PROXY is unsafe in a CGI environment")
	}
	if httpProxy == "" {
		httpProxy = all
	}
	if httpsProxy == "" {
		httpsProxy = all
	}
	var server, exceptions string
	if httpProxy == "" || httpsProxy == "" {
		var err error
		server, exceptions, err = registryProxy()
		if err != nil {
			return err
		}
	}
	r.bypass = append(r.bypass, parseBypass([]string{env("NO_PROXY"), "localhost", "127.0.0.0/8", "::1"})...)
	var err error
	r.http, err = systemRoute("http", httpProxy, server, exceptions)
	if err != nil {
		return err
	}
	r.https, err = systemRoute("https", httpsProxy, server, exceptions)
	return err
}

func systemRoute(scheme, raw, server, exceptions string) (route, error) {
	var out route
	if raw == "" {
		raw = windowsServer(scheme, server)
		out.bypass = parseBypass([]string{exceptions})
	}
	if raw == "" {
		return out, nil
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	t, err := proxyTransport(raw)
	out.proxy = t
	return out, err
}

// WinINet's "https=" selects a proxy for HTTPS targets, not a TLS proxy.
func windowsServer(scheme, server string) string {
	var fallback string
	for token := range strings.SplitSeq(server, ";") {
		key, value, ok := strings.Cut(strings.TrimSpace(token), "=")
		value = strings.TrimSpace(value)
		switch {
		case !ok:
			if key != "" {
				fallback = key
			}
		case strings.EqualFold(strings.TrimSpace(key), scheme):
			return value
		case strings.EqualFold(strings.TrimSpace(key), "socks") && value != "":
			if !strings.Contains(value, "://") {
				value = "socks4://" + value
			}
			fallback = value
		}
	}
	return fallback
}

type bypassRule struct {
	host, port string
	prefix     netip.Prefix
}

type bypassList []bypassRule

func parseBypass(entries []string) bypassList {
	var list bypassList
	for _, entry := range entries {
		for _, raw := range strings.FieldsFunc(entry, func(r rune) bool { return r == ',' || r == ';' }) {
			raw = strings.ToLower(strings.TrimSpace(raw))
			if raw == "" {
				continue
			}
			if prefix, err := netip.ParsePrefix(raw); err == nil {
				list = append(list, bypassRule{prefix: prefix})
				continue
			}
			host, port, err := net.SplitHostPort(raw)
			if err != nil {
				host = strings.TrimSuffix(strings.TrimPrefix(raw, "["), "]")
			}
			if ip, err := netip.ParseAddr(host); err == nil {
				ip = ip.Unmap()
				list = append(list, bypassRule{prefix: netip.PrefixFrom(ip, ip.BitLen()), port: port})
				continue
			}
			host = strings.TrimSuffix(host, ".")
			if host != "" {
				list = append(list, bypassRule{host: host, port: port})
			}
		}
	}
	return list
}

func (list bypassList) matches(u *url.URL) bool {
	if len(list) == 0 {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	ip, _ := netip.ParseAddr(host)
	if ip.IsValid() {
		ip = ip.Unmap()
		host = ip.String()
	}
	for _, rule := range list {
		if rule.port != "" && rule.port != port {
			continue
		}
		switch {
		case rule.prefix.IsValid():
			if rule.prefix.Contains(ip) {
				return true
			}
		case rule.host == "<local>":
			if !ip.IsValid() && !strings.Contains(host, ".") {
				return true
			}
		case strings.ContainsAny(rule.host, "*?"):
			if match, _ := path.Match(rule.host, host); match {
				return true
			}
		case rule.host == host:
			return true
		case !ip.IsValid() && strings.HasSuffix(host, "."+strings.TrimPrefix(rule.host, ".")):
			return true
		}
	}
	return false
}
