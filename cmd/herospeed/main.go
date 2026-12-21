package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"github.com/TechnoRed2026/herospeed/internal/proxy"
	"github.com/TechnoRed2026/herospeed/internal/store"
	"golang.org/x/term"
)

var version, build = "0.1.0", "dev"

const usage = `HeroSpeed - Ookla speed test for the terminal

Usage
  herospeed                       open the interactive dashboard
  herospeed run [flags]           run one test (also: herospeed [flags])
  herospeed servers [flags]       list nearby Ookla servers
  herospeed history [flags]       show saved results
  herospeed proxy SUBCOMMAND      list | add NAME URL | use NAME | rm NAME | bypass HOSTS | test [NAME]
  herospeed config [set KEY VAL]  show or change saved defaults
  herospeed update [--check]      install the latest release
  herospeed version | help

Run flags
  -s, --server ID        Ookla server ID (default: best of the nearest five)
      --protocol P       auto | tcp | http            (default auto)
  -p, --proxy P          saved name, proxy URL, system or none
  -d, --duration D       seconds per transfer phase, 3-60  (default 10)
  -c, --connections N    parallel connections, 1-16        (default 4)
      --no-download      skip the download phase
      --no-upload        skip the upload phase
      --json | --csv | --simple    machine-friendly output
      --bytes            show MB/s instead of Mbps
      --no-save          do not add the result to history
      --accept           accept Ookla's personal, non-commercial use notice

Proxies: http://, https://, socks4://, socks4a://, socks5://, socks5h://.
Write passwords as ${ENV_VAR}:  socks5://alice:${PROXY_PASS}@host:1080`

const notice = `herospeed measures against Ookla Speedtest servers. Ookla permits this for
personal, non-commercial use only: https://www.speedtest.net/about/terms
A test transfers real data (tens to hundreds of MB).`

type app struct {
	dir      string
	settings store.Settings
	out, err io.Writer
	stdinTTY bool
	outTTY   bool
	errTTY   bool
}

func (a *app) save() error { return store.SaveSettings(a.dir, a.settings) }

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string) int {
	a := &app{out: os.Stdout, err: os.Stderr,
		stdinTTY: term.IsTerminal(int(os.Stdin.Fd())),
		outTTY:   term.IsTerminal(int(os.Stdout.Fd())),
		errTTY:   term.IsTerminal(int(os.Stderr.Fd()))}
	cmd := "run"
	if len(args) == 1 && (args[0] == "--version" || args[0] == "-v") {
		args = []string{"version"}
	}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	} else if len(args) == 0 && a.stdinTTY && a.outTTY {
		cmd = "tui"
	}
	switch cmd {
	case "help":
		fmt.Fprintln(a.out, usage)
		return 0
	case "version":
		fmt.Fprintf(a.out, "herospeed %s (%s)\n", version, build)
		return 0
	case "update":
		return a.finish(a.update(ctx, args))
	}
	if err := a.load(); err != nil {
		fmt.Fprintln(a.err, "herospeed:", err)
		return 1
	}
	var err error
	switch cmd {
	case "run":
		err = a.runCmd(ctx, args)
	case "tui":
		err = a.tui(ctx)
	case "servers":
		err = a.serversCmd(ctx, args)
	case "history":
		err = a.historyCmd(args)
	case "proxy":
		err = a.proxyCmd(ctx, args)
	case "config":
		err = a.configCmd(args)
	default:
		fmt.Fprintf(a.err, "herospeed: unknown command %q\n\n%s\n", cmd, usage)
		return 2
	}
	return a.finish(err)
}

func (a *app) load() error {
	dir, err := store.Dir()
	if err != nil {
		return err
	}
	s, err := store.LoadSettings(dir)
	if err != nil {
		return fmt.Errorf("settings.json in %s is unreadable (%v); fix or delete it", dir, err)
	}
	a.dir, a.settings = dir, s
	return nil
}

var errUsage = errors.New("usage")

func (a *app) finish(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, context.Canceled):
		fmt.Fprintln(a.err, "cancelled")
		return 130
	case errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errUsage):
		return 2
	}
	fmt.Fprintln(a.err, "herospeed:", err)
	return 1
}

// flags builds a FlagSet that prints to stderr and accepts -x and --x forms.
func (a *app) flags(name string) *flag.FlagSet {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(a.err)
	f.Usage = func() { fmt.Fprintln(a.err, usage) }
	return f
}

func alias(f *flag.FlagSet, short, long string) {
	if v := f.Lookup(long); v != nil {
		f.Var(v.Value, short, "")
	}
}

func parse(f *flag.FlagSet, args []string) error {
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return flag.ErrHelp
		}
		return errUsage
	}
	return nil
}

// acceptNotice makes sure the user has seen Ookla's terms once.
func (a *app) acceptNotice(accept bool) error {
	if a.settings.Accepted {
		return nil
	}
	if !accept {
		if !a.stdinTTY {
			return fmt.Errorf("first run: read the notice below, then pass --accept\n\n%s", notice)
		}
		fmt.Fprintf(a.err, "%s\n\nContinue? [y/N] ", notice)
		var answer string
		fmt.Fscanln(os.Stdin, &answer)
		if answer = strings.ToLower(strings.TrimSpace(answer)); answer != "y" && answer != "yes" {
			return errors.New("not accepted")
		}
	}
	a.settings.Accepted = true
	return a.save()
}

func (a *app) proxyDeps(override string) (*proxy.Config, error) {
	cfg := a.settings.Proxy
	if _, err := cfg.Client(override); err != nil {
		return nil, err
	}
	return &cfg, nil
}
