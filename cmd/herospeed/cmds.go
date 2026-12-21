package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/TechnoRed2026/herospeed/internal/ookla"
	"github.com/TechnoRed2026/herospeed/internal/store"
)

func (a *app) serversCmd(ctx context.Context, args []string) error {
	f := a.flags("servers")
	var (
		search, prox, protocol string
		limit                  int
		asJSON, doPing, accept bool
	)
	f.StringVar(&search, "search", "", "")
	f.StringVar(&prox, "proxy", "", "")
	f.StringVar(&protocol, "protocol", "", "")
	f.IntVar(&limit, "limit", 20, "")
	f.BoolVar(&asJSON, "json", false, "")
	f.BoolVar(&doPing, "ping", false, "")
	f.BoolVar(&accept, "accept", false, "")
	alias(f, "p", "proxy")
	if err := parse(f, args); err != nil {
		return err
	}
	if err := a.acceptNotice(accept); err != nil {
		return err
	}
	o, err := a.engine(prox)
	if err != nil {
		return err
	}
	if protocol != "" {
		if !validProtocol(protocol) {
			return fmt.Errorf("--protocol must be auto, tcp or http")
		}
		o.Protocol = protocol
	}
	list, err := ookla.Servers(ctx, o.Client, limit, search)
	if err != nil {
		return explain(err, o)
	}
	var probes []ookla.Probe
	if doPing {
		if a.errTTY {
			fmt.Fprintf(a.err, "measuring latency to %d servers...\r", len(list))
		}
		probes = ookla.ProbeServers(ctx, o, list, 3)
		if a.errTTY {
			fmt.Fprint(a.err, "\r\x1b[K")
		}
	}
	if asJSON {
		type row struct {
			ookla.Server
			Protocol string   `json:"protocol,omitempty"`
			PingMS   *float64 `json:"ping_ms,omitempty"`
		}
		rows := make([]row, len(list))
		for i, s := range list {
			rows[i].Server = s
			if probes != nil && probes[i].Err == nil {
				rows[i].Protocol, rows[i].PingMS = probes[i].Protocol, &probes[i].Latency.Avg
			}
		}
		enc := json.NewEncoder(a.out)
		enc.SetIndent("", "  ")
		return enc.Encode(rows)
	}
	tw := tabwriter.NewWriter(a.out, 0, 2, 2, ' ', 0)
	head := "ID\tDIST\tSERVER\tCOUNTRY"
	if doPing {
		head += "\tPING\tVIA"
	}
	fmt.Fprintln(tw, head)
	for i, s := range list {
		line := fmt.Sprintf("%s\t%s\t%s\t%s", s.ID, km(s.Distance), s.Label(), s.Country)
		if doPing {
			if p := probes[i]; p.Err == nil {
				line += fmt.Sprintf("\t%s\t%s", ms(p.Latency.Avg), p.Protocol)
			} else {
				line += "\t-\t-"
			}
		}
		fmt.Fprintln(tw, line)
	}
	return tw.Flush()
}

func km(d float64) string {
	if d <= 0 {
		return "-"
	}
	return fmt.Sprintf("%.0f km", d)
}

func (a *app) historyCmd(args []string) error {
	f := a.flags("history")
	var limit int
	var asJSON, asCSV, clear, bytesUnit bool
	f.IntVar(&limit, "limit", 15, "")
	f.BoolVar(&asJSON, "json", false, "")
	f.BoolVar(&asCSV, "csv", false, "")
	f.BoolVar(&clear, "clear", false, "")
	f.BoolVar(&bytesUnit, "bytes", false, "")
	if err := parse(f, args); err != nil {
		return err
	}
	if clear {
		return store.ClearHistory(a.dir)
	}
	all, err := store.LoadHistory(a.dir)
	if err != nil {
		return err
	}
	if limit > 0 && len(all) > limit && !asCSV && !asJSON {
		all = all[len(all)-limit:]
	}
	switch {
	case asJSON:
		if all == nil {
			all = []ookla.Result{}
		}
		enc := json.NewEncoder(a.out)
		enc.SetIndent("", "  ")
		return enc.Encode(all)
	case asCSV:
		return store.WriteCSV(a.out, all)
	}
	if len(all) == 0 {
		fmt.Fprintln(a.out, "No results yet. Run: herospeed run")
		return nil
	}
	unit := a.settings.Unit
	if bytesUnit {
		unit = "MBps"
	}
	tw := tabwriter.NewWriter(a.out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "WHEN\tPING\tDOWNLOAD\tUPLOAD\tSERVER\tVIA")
	now := time.Now()
	for i := len(all) - 1; i >= 0; i-- {
		r := all[i]
		d, u := "-", "-"
		if r.Download != nil {
			d = speed(r.Download.Mbps, unit)
		}
		if r.Upload != nil {
			u = speed(r.Upload.Mbps, unit)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", ago(r.Time, now), ms(r.Ping.Avg), d, u, trunc(r.Server.Label(), 36), r.Protocol)
	}
	return tw.Flush()
}

func (a *app) configCmd(args []string) error {
	s := &a.settings
	if len(args) == 0 {
		fmt.Fprintf(a.out, "data dir     %s\nprotocol     %s\nserver       %s\nduration     %d s\nconnections  %d\nunit         %s\nproxy        %s\n",
			a.dir, s.Protocol, orAuto(s.Server), s.DurationSec, s.Conns, s.Unit, a.settings.Proxy.Describe(""))
		return nil
	}
	if args[0] != "set" || len(args) != 3 {
		return fmt.Errorf("usage: herospeed config [set protocol|server|duration|connections|unit VALUE]")
	}
	key, val := args[1], args[2]
	switch key {
	case "protocol":
		if !validProtocol(val) {
			return fmt.Errorf("protocol must be auto, tcp or http")
		}
		s.Protocol = val
	case "server":
		if val == "auto" {
			val = ""
		} else if n, err := strconv.Atoi(val); err != nil || n < 1 {
			return fmt.Errorf("server must be an Ookla server ID or auto")
		}
		s.Server = val
	case "duration":
		n, err := strconv.Atoi(val)
		if err != nil || n < 3 || n > 60 {
			return fmt.Errorf("duration must be 3-60 seconds")
		}
		s.DurationSec = n
	case "connections":
		n, err := strconv.Atoi(val)
		if err != nil || n < 1 || n > 16 {
			return fmt.Errorf("connections must be 1-16")
		}
		s.Conns = n
	case "unit":
		switch strings.ToLower(val) {
		case "mbps", "bits":
			s.Unit = "mbps"
		case "mb/s", "mbytes", "bytes":
			s.Unit = "MBps"
		default:
			return fmt.Errorf("unit must be mbps or mb/s")
		}
	default:
		return fmt.Errorf("unknown setting %q", key)
	}
	return a.save()
}

func orAuto(s string) string {
	if s == "" {
		return "auto"
	}
	return s
}

func (a *app) proxyCmd(ctx context.Context, args []string) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	s := &a.settings
	switch args[0] {
	case "list":
		names := make([]string, 0, len(s.Proxy.Named))
		for n := range s.Proxy.Named {
			names = append(names, n)
		}
		sort.Strings(names)
		cur := s.Proxy.Default
		mark := func(n string) string {
			if strings.EqualFold(n, cur) {
				return "*"
			}
			return " "
		}
		fmt.Fprintf(a.out, "%s system\n%s none\n", mark("system"), mark("none"))
		for _, n := range names {
			fmt.Fprintf(a.out, "%s %s  %s\n", mark(n), n, s.Proxy.Describe(n))
		}
		if len(s.Proxy.NoProxy) > 0 {
			fmt.Fprintf(a.out, "\nbypass: %s\n", strings.Join(s.Proxy.NoProxy, ", "))
		}
		return nil
	case "add":
		if len(args) != 3 {
			return fmt.Errorf("usage: herospeed proxy add NAME URL")
		}
		name, raw := args[1], args[2]
		if strings.EqualFold(name, "system") || strings.EqualFold(name, "none") || strings.Contains(name, "://") || name == "" {
			return fmt.Errorf("invalid proxy name")
		}
		trial := s.Proxy
		trial.Named = map[string]string{name: raw}
		// A password written as ${VAR} is only resolved at use time; accept
		// it even if VAR is not set in this shell.
		if _, err := trial.Client(name); err != nil && !strings.Contains(err.Error(), "environment variable") {
			return err
		}
		if strings.Contains(raw, "@") && !strings.Contains(raw, "${") && !strings.Contains(raw, ":env:") {
			if u := strings.SplitN(raw, "@", 2)[0]; strings.Count(u, ":") >= 2 {
				fmt.Fprintln(a.err, "note: the password is stored in plain text in settings.json; prefer ${ENV_VAR}")
			}
		}
		s.Proxy.Named[name] = raw
		return a.save()
	case "rm", "remove":
		if len(args) != 2 {
			return fmt.Errorf("usage: herospeed proxy rm NAME")
		}
		if _, ok := s.Proxy.Named[args[1]]; !ok {
			return fmt.Errorf("no proxy named %q", args[1])
		}
		delete(s.Proxy.Named, args[1])
		if s.Proxy.Default == args[1] {
			s.Proxy.Default = "system"
		}
		return a.save()
	case "use":
		if len(args) != 2 {
			return fmt.Errorf("usage: herospeed proxy use NAME|system|none")
		}
		c := strings.ToLower(args[1])
		if _, ok := s.Proxy.Named[args[1]]; ok {
			c = args[1]
		} else if c != "system" && c != "none" {
			return fmt.Errorf("no proxy named %q (add it first)", args[1])
		}
		s.Proxy.Default = c
		return a.save()
	case "bypass":
		if len(args) != 2 {
			return fmt.Errorf("usage: herospeed proxy bypass 'localhost,*.lan' (empty string clears)")
		}
		s.Proxy.NoProxy = nil
		for _, h := range strings.Split(args[1], ",") {
			if h = strings.TrimSpace(h); h != "" {
				s.Proxy.NoProxy = append(s.Proxy.NoProxy, h)
			}
		}
		return a.save()
	case "test":
		choice := ""
		if len(args) > 1 {
			choice = args[1]
		}
		return a.proxyTest(ctx, choice)
	}
	return fmt.Errorf("unknown proxy command %q", args[0])
}

// proxyTest checks everything a speed test needs through the chosen proxy.
func (a *app) proxyTest(ctx context.Context, choice string) error {
	cfg := a.settings.Proxy
	fmt.Fprintf(a.out, "proxy       %s\n", cfg.Describe(choice))
	if ip, err := cfg.Test(ctx, choice); err != nil {
		fmt.Fprintf(a.out, "exit IP     failed: %v\n", err)
		return fmt.Errorf("proxy test failed")
	} else {
		fmt.Fprintf(a.out, "exit IP     %s\n", strings.TrimPrefix(ip, "Exit IP: "))
	}
	o, err := a.engine(choice)
	if err != nil {
		return err
	}
	servers, err := ookla.Servers(ctx, o.Client, 5, "")
	if err != nil {
		fmt.Fprintf(a.out, "directory   failed: %v\n", err)
		return fmt.Errorf("proxy test failed")
	}
	fmt.Fprintf(a.out, "directory   ok (%d servers near the exit)\n", len(servers))
	for _, proto := range []string{"tcp", "http"} {
		o.Protocol = proto
		p := ookla.ProbeServers(ctx, o, servers[:1], 3)[0]
		if p.Err != nil {
			fmt.Fprintf(a.out, "%-11s blocked (%v)\n", proto, p.Err)
			continue
		}
		fmt.Fprintf(a.out, "%-11s ok, %s to %s\n", proto, ms(p.Latency.Avg), p.Server.Label())
	}
	return nil
}
