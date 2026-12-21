package ookla

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Nearby is how many of the closest servers are probed when picking one.
const Nearby = 5

func (o *Options) conduitFor(s Server, protocol string) (conduit, error) {
	switch protocol {
	case "tcp":
		if s.Host == "" {
			return nil, errors.New("server has no TCP endpoint")
		}
		return &tcpConduit{host: s.Host, dial: o.Dial}, nil
	case "http":
		if s.base == "" {
			return nil, errors.New("server has no HTTPS endpoint")
		}
		return &httpConduit{base: s.base, client: o.Client}, nil
	}
	return nil, fmt.Errorf("unknown protocol %q (use auto, tcp or http)", protocol)
}

func protocols(choice string) []string {
	switch choice {
	case "tcp", "http":
		return []string{choice}
	}
	return []string{"tcp", "http"}
}

// Probe is one server's latency as seen from here.
type Probe struct {
	Server   Server
	Protocol string
	Latency  Latency
	Err      error
}

// Probe measures latency to each server concurrently. In auto mode the TCP
// protocol is tried first and HTTP only if TCP fails.
func ProbeServers(ctx context.Context, o Options, servers []Server, samples int) []Probe {
	o.defaults()
	out := make([]Probe, len(servers))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for i, s := range servers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			p := Probe{Server: s}
			for _, proto := range protocols(o.Protocol) {
				c, err := o.conduitFor(s, proto)
				if err != nil {
					p.Err = err
					continue
				}
				pctx, cancel := context.WithTimeout(ctx, 8*time.Second)
				ms, err := c.latency(pctx, samples)
				cancel()
				if err == nil && len(ms) > 0 {
					p.Protocol, p.Latency, p.Err = proto, latency(ms), nil
					break
				}
				p.Err = err
			}
			out[i] = p
		}()
	}
	wg.Wait()
	return out
}

// Pick returns the lowest-latency working probe, or an error describing the
// last failure.
func Pick(probes []Probe) (Probe, error) {
	var best *Probe
	var last error
	for i := range probes {
		p := &probes[i]
		if p.Err != nil || p.Protocol == "" {
			last = p.Err
			continue
		}
		if best == nil || p.Latency.Avg < best.Latency.Avg {
			best = p
		}
	}
	if best == nil {
		if last == nil {
			last = errors.New("no server answered")
		}
		return Probe{}, last
	}
	return *best, nil
}

// Run performs a full test: directory, server choice, latency, download and
// upload.
func Run(ctx context.Context, o Options) (Result, error) {
	o.defaults()
	o.report(Progress{Phase: "directory", Note: "asking Ookla for nearby servers"})
	servers, err := Servers(ctx, o.Client, 50, "")
	if err != nil {
		return Result{}, err
	}
	var chosen Probe
	if o.ServerID != "" {
		var cand *Server
		for i := range servers {
			if servers[i].ID == o.ServerID {
				cand = &servers[i]
			}
		}
		if cand == nil {
			// The ID may be outside the nearby list; the directory can find it.
			if found, err := Servers(ctx, o.Client, 20, o.ServerID); err == nil {
				for i := range found {
					if found[i].ID == o.ServerID {
						cand = &found[i]
					}
				}
			}
		}
		if cand == nil {
			return Result{}, fmt.Errorf("server %s is not in Ookla's list; try: herospeed servers --search NAME", o.ServerID)
		}
		o.report(Progress{Phase: "select", Note: cand.Label()})
		chosen, err = Pick(ProbeServers(ctx, o, []Server{*cand}, 3))
		if err != nil {
			return Result{}, fmt.Errorf("%s: %w", cand.Label(), err)
		}
	} else {
		cands := servers[:min(Nearby, len(servers))]
		o.report(Progress{Phase: "select", Note: fmt.Sprintf("testing latency to %d nearby servers", len(cands))})
		chosen, err = Pick(ProbeServers(ctx, o, cands, 3))
		if err != nil {
			return Result{}, fmt.Errorf("no nearby server could be reached: %w", err)
		}
	}
	return RunServer(ctx, o, chosen.Server, chosen.Protocol)
}

// RunServer measures one specific server over one specific protocol.
func RunServer(ctx context.Context, o Options, s Server, protocol string) (Result, error) {
	o.defaults()
	c, err := o.conduitFor(s, protocol)
	if err != nil {
		return Result{}, err
	}
	srv := s
	res := Result{Server: s, Protocol: protocol, Proxy: o.ProxyLabel}
	if o.Client != nil {
		res.ClientIP, res.ISP = ClientInfo(ctx, o.Client)
	}
	o.report(Progress{Phase: "ping", Server: &srv, Protocol: protocol, Note: s.Label()})
	ms, err := c.latency(ctx, o.Pings)
	if err != nil {
		return Result{}, fmt.Errorf("ping %s: %w", s.Label(), err)
	}
	res.Ping = latency(ms)
	o.report(Progress{Phase: "ping", Server: &srv, Protocol: protocol, Fraction: 1, Ping: res.Ping.Avg})
	if o.Download {
		t, err := o.runPhase(ctx, "download", &srv, protocol, c.download)
		if err != nil {
			return Result{}, fmt.Errorf("download: %w", err)
		}
		res.Download = &t
	}
	if o.Upload {
		t, err := o.runPhase(ctx, "upload", &srv, protocol, c.upload)
		if err != nil {
			return Result{}, fmt.Errorf("upload: %w", err)
		}
		res.Upload = &t
	}
	res.Time = time.Now().UTC()
	o.report(Progress{Phase: "done", Server: &srv, Protocol: protocol, Fraction: 1})
	return res, nil
}

func (o *Options) runPhase(ctx context.Context, name string, srv *Server, protocol string,
	worker func(context.Context, func(int64)) error) (Transfer, error) {
	pctx, cancel := context.WithTimeout(ctx, o.Duration)
	defer cancel()
	var total atomic.Int64
	add := func(n int64) { total.Add(n) }
	var live atomic.Int32
	failures := make(chan error, o.Conns)
	for range o.Conns {
		live.Add(1)
		go func() {
			err := worker(pctx, add)
			live.Add(-1)
			failures <- err
		}()
	}
	start := time.Now()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	samples := []sample{{0, 0}}
	var firstErr error
	finished := 0
	snap := func() sample {
		s := sample{time.Since(start), total.Load()}
		samples = append(samples, s)
		return s
	}
loop:
	for {
		select {
		case <-ticker.C:
			s := snap()
			rate := 0.0
			for i := len(samples) - 2; i >= 0; i-- {
				if s.t-samples[i].t >= time.Second || i == 0 {
					if span := (s.t - samples[i].t).Seconds(); span > 0 {
						rate = float64(s.b-samples[i].b) * 8 / span / 1e6
					}
					break
				}
			}
			o.report(Progress{Phase: name, Server: srv, Protocol: protocol,
				Fraction: min(1, float64(s.t)/float64(o.Duration)), Mbps: rate})
		case err := <-failures:
			finished++
			if err != nil && pctx.Err() == nil && firstErr == nil {
				firstErr = err
			}
			if finished == o.Conns {
				break loop
			}
		case <-pctx.Done():
			break loop
		}
	}
	end := snap()
	cancel()
	// Workers close their sockets when the context ends; give them a moment.
	deadline := time.After(2 * time.Second)
	for finished < o.Conns {
		select {
		case <-failures:
			finished++
		case <-deadline:
			finished = o.Conns
		}
	}
	if err := ctx.Err(); err != nil {
		return Transfer{}, err
	}
	if end.b == 0 {
		if firstErr == nil {
			firstErr = errors.New("no data transferred")
		}
		return Transfer{}, firstErr
	}
	if firstErr != nil && end.t < o.Duration/2 {
		return Transfer{}, fmt.Errorf("connections dropped early: %w", firstErr)
	}
	t := summarize(samples, o.Duration)
	o.report(Progress{Phase: name, Server: srv, Protocol: protocol, Fraction: 1, Mbps: t.Mbps})
	return t, nil
}

// SortByDistance orders servers by the directory's distance estimate.
func SortByDistance(s []Server) {
	sort.SliceStable(s, func(i, j int) bool { return s[i].Distance < s[j].Distance })
}
