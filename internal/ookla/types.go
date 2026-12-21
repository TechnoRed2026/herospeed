// Package ookla measures throughput against Ookla Speedtest servers.
//
// Two wire protocols are supported. The TCP protocol (HI, PING, DOWNLOAD,
// UPLOAD on the server's advertised host:port, usually 8080) is the one the
// official apps use. The legacy HTTP protocol (latency.txt, random*.jpg,
// upload.php) is kept as a fallback for networks that only pass HTTPS.
// Servers always come from Ookla's own server directory.
package ookla

import (
	"context"
	"net"
	"time"
)

// Server is an Ookla test server from the directory.
type Server struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Sponsor  string  `json:"sponsor"`
	Country  string  `json:"country"`
	Host     string  `json:"host"`
	Distance float64 `json:"distance_km"`
	base     string  // HTTPS base URL for the HTTP protocol
}

// Label is a short human description such as "Frankfurt - Example Net".
func (s Server) Label() string {
	switch {
	case s.Name != "" && s.Sponsor != "":
		return s.Name + " - " + s.Sponsor
	case s.Name != "":
		return s.Name
	default:
		return s.Sponsor
	}
}

// Latency summarises ping samples in milliseconds. Jitter is the mean
// absolute difference between consecutive round trips.
type Latency struct {
	Min    float64 `json:"min_ms"`
	Avg    float64 `json:"avg_ms"`
	Max    float64 `json:"max_ms"`
	Jitter float64 `json:"jitter_ms"`
}

// Transfer is one measured direction. Mbps is the mean over the measured
// window after the TCP ramp-up; PeakMbps is the best one-second window.
type Transfer struct {
	Mbps     float64 `json:"mbps"`
	PeakMbps float64 `json:"peak_mbps"`
	Bytes    int64   `json:"bytes"`
	Seconds  float64 `json:"seconds"`
	// Series is the rate in Mbps for each half second, for sparklines.
	Series []float64 `json:"series,omitempty"`
}

// Result is one finished test.
type Result struct {
	Time     time.Time `json:"time"`
	Server   Server    `json:"server"`
	Protocol string    `json:"protocol"`
	Proxy    string    `json:"proxy"`
	ClientIP string    `json:"client_ip,omitempty"`
	ISP      string    `json:"isp,omitempty"`
	Ping     Latency   `json:"ping"`
	Download *Transfer `json:"download,omitempty"`
	Upload   *Transfer `json:"upload,omitempty"`
}

// Progress is delivered synchronously from the measuring goroutines; keep
// callbacks quick.
type Progress struct {
	Phase    string  // directory, select, ping, download, upload, done
	Note     string  // short detail such as the server being probed
	Fraction float64 // 0..1 within the phase
	Mbps     float64 // current rate over about one second
	Ping     float64 // most recent round trip in ms
	Server   *Server // set once a server is chosen
	Protocol string  // set once a protocol is chosen
}

// Options configure Run and Probe.
type Options struct {
	ServerID string        // "" picks the best nearby server
	Protocol string        // "auto" (default), "tcp" or "http"
	Duration time.Duration // per transfer phase; default 10 s
	Conns    int           // parallel connections; default 4
	Download bool
	Upload   bool
	Pings    int // latency samples; default 10

	// Client carries directory and HTTP-protocol traffic; Dial carries the TCP
	// protocol. Both should honour the same proxy choice.
	Client *Client
	Dial   func(ctx context.Context, network, address string) (net.Conn, error)

	// ProxyLabel is recorded in results; it must not contain credentials.
	ProxyLabel string
	Progress   func(Progress)
}

func (o *Options) defaults() {
	if o.Protocol == "" {
		o.Protocol = "auto"
	}
	if o.Duration <= 0 {
		o.Duration = 10 * time.Second
	}
	if o.Conns <= 0 {
		o.Conns = 4
	}
	if o.Pings <= 0 {
		o.Pings = 10
	}
	if o.Dial == nil {
		var d net.Dialer
		o.Dial = d.DialContext
	}
}

func (o *Options) report(p Progress) {
	if o.Progress != nil {
		o.Progress(p)
	}
}
