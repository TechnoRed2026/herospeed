package proxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// DialFunc opens a TCP connection, possibly through a proxy.
type DialFunc func(ctx context.Context, network, address string) (net.Conn, error)

// Dialer returns a TCP dialer that follows the same proxy choice, bypass list
// and system settings as Client. HTTP and HTTPS proxies are used through
// CONNECT, SOCKS proxies through their own handshake. Many HTTP proxies only
// allow CONNECT to port 443, so raw TCP tests can fail there while HTTPS works.
func (c Config) Dialer(override string) (DialFunc, error) {
	r, err := c.routes(override)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		target := &url.URL{Scheme: "https", Host: address}
		tr := r.transport(target)
		if tr.Proxy != nil {
			p, err := tr.Proxy(&http.Request{URL: target, Header: http.Header{}})
			if err != nil {
				return nil, err
			}
			if p != nil {
				return connectVia(ctx, p, address)
			}
		}
		return tr.DialContext(ctx, network, address)
	}, nil
}

// Describe returns a safe, credential-free label for the selected proxy.
func (c Config) Describe(override string) string {
	choice := strings.TrimSpace(override)
	if choice == "" {
		choice = strings.TrimSpace(c.Default)
	}
	switch strings.ToLower(choice) {
	case "":
		return "system"
	case "none", "system":
		return strings.ToLower(choice)
	}
	raw := choice
	name := ""
	if v, ok := c.Named[choice]; ok {
		name, raw = choice, v
	}
	if u, err := url.Parse(strings.NewReplacer("{", "%7B", "}", "%7D").Replace(raw)); err == nil && u.Host != "" {
		label := u.Scheme + "://" + u.Host
		if name != "" {
			return name + " (" + label + ")"
		}
		return label
	}
	if name != "" {
		return name
	}
	return "custom"
}

func connectVia(ctx context.Context, p *url.URL, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", p.Host)
	if err != nil {
		return nil, err
	}
	if p.Scheme == "https" {
		tc := tls.Client(conn, &tls.Config{ServerName: p.Hostname(), MinVersion: tls.VersionTLS12})
		if err := tc.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, errors.New("proxy TLS handshake failed")
		}
		conn = tc
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	req := "CONNECT " + address + " HTTP/1.1\r\nHost: " + address + "\r\nUser-Agent: herospeed\r\n"
	if p.User != nil {
		pass, _ := p.User.Password()
		req += "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(p.User.Username()+":"+pass)) + "\r\n"
	}
	req += "\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		conn.Close()
		return nil, errors.New("proxy CONNECT failed")
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("proxy CONNECT failed")
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		conn.Close()
		return nil, fmt.Errorf("proxy refused CONNECT to %s (HTTP %d)", address, resp.StatusCode)
	}
	if !stop() {
		conn.Close()
		return nil, ctx.Err()
	}
	if br.Buffered() > 0 {
		return &bufferedConn{Conn: conn, r: br}, nil
	}
	return conn, nil
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (b *bufferedConn) Read(p []byte) (int, error) { return b.r.Read(p) }
