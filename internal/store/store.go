// Package store keeps herospeed's settings and result history on disk.
package store

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/TechnoRed2026/herospeed/internal/ookla"
	"github.com/TechnoRed2026/herospeed/internal/proxy"
)

// Settings are the user's saved defaults. Proxy passwords should be written as
// ${ENV_VAR} references so they never land in this file.
type Settings struct {
	Accepted    bool         `json:"accepted"`
	Proxy       proxy.Config `json:"proxy"`
	Server      string       `json:"server"`
	Protocol    string       `json:"protocol"`
	DurationSec int          `json:"duration_sec"`
	Conns       int          `json:"connections"`
	Unit        string       `json:"unit"`
}

// Defaults returns the settings used before anything is saved.
func Defaults() Settings {
	return Settings{Protocol: "auto", DurationSec: 10, Conns: 4, Unit: "mbps",
		Proxy: proxy.Config{Default: "system", Named: map[string]string{}}}
}

// Dir is the data directory: $HEROSPEED_CONFIG, else the per-user config dir.
func Dir() (string, error) {
	if d := strings.TrimSpace(os.Getenv("HEROSPEED_CONFIG")); d != "" {
		return d, nil
	}
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "herospeed"), nil
}

func write(path string, v any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	err = enc.Encode(v)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func read(path string, v any) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// LoadSettings reads settings.json, filling gaps with defaults.
func LoadSettings(dir string) (Settings, error) {
	s := Defaults()
	if err := read(filepath.Join(dir, "settings.json"), &s); err != nil {
		return Defaults(), err
	}
	d := Defaults()
	if s.Protocol == "" {
		s.Protocol = d.Protocol
	}
	if s.DurationSec < 3 || s.DurationSec > 60 {
		s.DurationSec = d.DurationSec
	}
	if s.Conns < 1 || s.Conns > 16 {
		s.Conns = d.Conns
	}
	if s.Unit != "mbps" && s.Unit != "MBps" {
		s.Unit = d.Unit
	}
	if s.Proxy.Named == nil {
		s.Proxy.Named = map[string]string{}
	}
	if s.Proxy.Default == "" {
		s.Proxy.Default = "system"
	}
	return s, nil
}

func SaveSettings(dir string, s Settings) error { return write(filepath.Join(dir, "settings.json"), s) }

const maxHistory = 500

// LoadHistory returns results oldest first.
func LoadHistory(dir string) ([]ookla.Result, error) {
	var r []ookla.Result
	err := read(filepath.Join(dir, "history.json"), &r)
	return r, err
}

// AppendHistory adds a result, keeping the newest 500.
func AppendHistory(dir string, r ookla.Result) error {
	all, err := LoadHistory(dir)
	if err != nil {
		return err
	}
	all = append(all, r)
	if len(all) > maxHistory {
		all = all[len(all)-maxHistory:]
	}
	return write(filepath.Join(dir, "history.json"), all)
}

func ClearHistory(dir string) error {
	err := os.Remove(filepath.Join(dir, "history.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Names from the directory are untrusted; keep them from becoming formulas.
func csvText(s string) string {
	if v := strings.TrimSpace(s); v != "" && strings.ContainsAny(v[:1], "=+-@") {
		return "'" + s
	}
	return s
}

// WriteCSV writes a header and one row per result, newest last, in UTC.
func WriteCSV(w io.Writer, rs []ookla.Result) error {
	out := csv.NewWriter(w)
	head := []string{"time", "server_id", "server", "protocol", "proxy", "ping_ms", "jitter_ms", "download_mbps", "upload_mbps"}
	if err := out.Write(head); err != nil {
		return err
	}
	f := func(t *ookla.Transfer) string {
		if t == nil {
			return ""
		}
		return strconv.FormatFloat(t.Mbps, 'f', 2, 64)
	}
	for _, r := range rs {
		row := []string{r.Time.UTC().Format(time.RFC3339), r.Server.ID, csvText(r.Server.Label()), r.Protocol, csvText(r.Proxy),
			strconv.FormatFloat(r.Ping.Avg, 'f', 2, 64), strconv.FormatFloat(r.Ping.Jitter, 'f', 2, 64), f(r.Download), f(r.Upload)}
		if err := out.Write(row); err != nil {
			return err
		}
	}
	out.Flush()
	return out.Error()
}
