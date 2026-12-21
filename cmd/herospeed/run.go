package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/TechnoRed2026/herospeed/internal/ookla"
	"github.com/TechnoRed2026/herospeed/internal/store"
	"github.com/charmbracelet/lipgloss"
)

// engine prepares Options with a client and TCP dialer that share one proxy choice.
func (a *app) engine(proxyChoice string) (ookla.Options, error) {
	cfg := a.settings.Proxy
	hc, err := cfg.Client(proxyChoice)
	if err != nil {
		return ookla.Options{}, err
	}
	dial, err := cfg.Dialer(proxyChoice)
	if err != nil {
		return ookla.Options{}, err
	}
	return ookla.Options{
		Client:     ookla.NewClient(hc),
		Dial:       dial,
		ProxyLabel: cfg.Describe(proxyChoice),
		Protocol:   a.settings.Protocol,
		Duration:   time.Duration(a.settings.DurationSec) * time.Second,
		Conns:      a.settings.Conns,
		ServerID:   a.settings.Server,
		Download:   true,
		Upload:     true,
	}, nil
}

func validProtocol(p string) bool { return p == "auto" || p == "tcp" || p == "http" }

func (a *app) runCmd(ctx context.Context, args []string) error {
	f := a.flags("run")
	var (
		server, protocol, prox            string
		dur, conns                        int
		noDown, noUp, asJSON, asCSV, simp bool
		bytesUnit, noSave, accept         bool
	)
	f.StringVar(&server, "server", "", "")
	f.StringVar(&protocol, "protocol", "", "")
	f.StringVar(&prox, "proxy", "", "")
	f.IntVar(&dur, "duration", 0, "")
	f.IntVar(&conns, "connections", 0, "")
	f.BoolVar(&noDown, "no-download", false, "")
	f.BoolVar(&noUp, "no-upload", false, "")
	f.BoolVar(&asJSON, "json", false, "")
	f.BoolVar(&asCSV, "csv", false, "")
	f.BoolVar(&simp, "simple", false, "")
	f.BoolVar(&bytesUnit, "bytes", false, "")
	f.BoolVar(&noSave, "no-save", false, "")
	f.BoolVar(&accept, "accept", false, "")
	alias(f, "s", "server")
	alias(f, "p", "proxy")
	alias(f, "d", "duration")
	alias(f, "c", "connections")
	if err := parse(f, args); err != nil {
		return err
	}
	if f.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q (see: herospeed help)", f.Arg(0))
	}
	if err := a.acceptNotice(accept); err != nil {
		return err
	}
	o, err := a.engine(prox)
	if err != nil {
		return err
	}
	if server != "" {
		if server == "auto" {
			server = ""
		}
		o.ServerID = server
	}
	if protocol != "" {
		if !validProtocol(protocol) {
			return fmt.Errorf("--protocol must be auto, tcp or http")
		}
		o.Protocol = protocol
	}
	if dur != 0 {
		if dur < 3 || dur > 60 {
			return errors.New("--duration must be 3-60 seconds")
		}
		o.Duration = time.Duration(dur) * time.Second
	}
	if conns != 0 {
		if conns < 1 || conns > 16 {
			return errors.New("--connections must be 1-16")
		}
		o.Conns = conns
	}
	o.Download, o.Upload = !noDown, !noUp
	unit := a.settings.Unit
	if bytesUnit {
		unit = "MBps"
	}

	pal := newPalette(a.err)
	var live *liveLine
	if a.errTTY {
		live = &liveLine{w: a.err, p: pal}
		o.Progress = func(p ookla.Progress) { live.show(p, unit) }
	}
	res, err := ookla.Run(ctx, o)
	if live != nil {
		live.clear()
	}
	if err != nil {
		return explain(err, o)
	}
	if !noSave {
		if err := store.AppendHistory(a.dir, res); err != nil {
			fmt.Fprintln(a.err, "herospeed: could not save history:", err)
		}
	}
	switch {
	case asJSON:
		enc := json.NewEncoder(a.out)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	case asCSV:
		return store.WriteCSV(a.out, []ookla.Result{res})
	case simp || !a.outTTY:
		printSimple(a, res, unit)
	default:
		printCard(a, res, unit)
	}
	return nil
}

// explain adds a practical hint to the failures people actually hit.
func explain(err error, o ookla.Options) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "proxy refused CONNECT"):
		return fmt.Errorf("%w\n  hint: many HTTP proxies only allow CONNECT to port 443. Use --protocol http, or a SOCKS5 proxy", err)
	case strings.Contains(msg, "Ookla directory") && o.ProxyLabel != "none":
		return fmt.Errorf("%w\n  hint: check the proxy with: herospeed proxy test", err)
	}
	return err
}

func printSimple(a *app, r ookla.Result, unit string) {
	fmt.Fprintf(a.out, "Server: %s (%s, %s)\n", r.Server.Label(), r.Server.ID, r.Protocol)
	fmt.Fprintf(a.out, "Ping: %s\nJitter: %s\n", ms(r.Ping.Avg), ms(r.Ping.Jitter))
	if r.Download != nil {
		fmt.Fprintf(a.out, "Download: %s\n", speed(r.Download.Mbps, unit))
	}
	if r.Upload != nil {
		fmt.Fprintf(a.out, "Upload: %s\n", speed(r.Upload.Mbps, unit))
	}
}

func printCard(a *app, r ookla.Result, unit string) {
	p := newPalette(a.out)
	w := a.out
	label := func(s string) string { return p.dim.Render(pad(s, 9)) }
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  %s %s\n\n", p.brand.Render("HeroSpeed"), p.dim.Render("v"+version))
	srv := r.Server.Label()
	extra := []string{"#" + r.Server.ID, r.Protocol}
	if r.Server.Distance > 0 {
		extra = append(extra, fmt.Sprintf("%.0f km", r.Server.Distance))
	}
	fmt.Fprintf(w, "  %s%s  %s\n", label("Server"), p.bold.Render(srv), p.dim.Render(strings.Join(extra, " · ")))
	if r.ISP != "" || r.ClientIP != "" {
		fmt.Fprintf(w, "  %s%s\n", label("Client"), strings.TrimSpace(r.ISP+"  "+p.dim.Render(r.ClientIP)))
	}
	fmt.Fprintf(w, "  %s%s\n\n", label("Proxy"), r.Proxy)
	fmt.Fprintf(w, "  %s%s   %s%s\n\n", label("Ping"), p.bold.Render(ms(r.Ping.Avg)), p.dim.Render("jitter "), ms(r.Ping.Jitter))
	row := func(arrow, name string, st lipgloss.Style, t *ookla.Transfer) {
		if t == nil {
			return
		}
		fmt.Fprintf(w, "  %s %s %s  %s\n", st.Render(arrow), st.Render(pad(name, 8)),
			st.Bold(true).Render(rpad(speed(t.Mbps, unit), 12)), st.Render(spark(t.Series, 24, false)))
		fmt.Fprintf(w, "    %s\n", p.dim.Render(fmt.Sprintf("%s peak · %s in %.0f s", speed(t.PeakMbps, unit), bytesText(t.Bytes), t.Seconds)))
	}
	row("↓", "Download", p.down, r.Download)
	row("↑", "Upload", p.up, r.Upload)
	fmt.Fprintln(w)
}
