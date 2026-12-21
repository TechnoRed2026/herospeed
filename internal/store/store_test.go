package store

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TechnoRed2026/herospeed/internal/ookla"
)

func TestSettingsRoundTripAndDefaults(t *testing.T) {
	dir := t.TempDir()
	s, err := LoadSettings(dir)
	if err != nil || s.Protocol != "auto" || s.Conns != 4 || s.Proxy.Default != "system" {
		t.Fatalf("defaults = %+v, %v", s, err)
	}
	s.Accepted, s.Proxy.Named["office"] = true, "socks5://alice:${PW}@p.example:1080"
	s.DurationSec = 999 // out of range, must be repaired on load
	if err := SaveSettings(dir, s); err != nil {
		t.Fatal(err)
	}
	got, err := LoadSettings(dir)
	if err != nil || !got.Accepted || got.Proxy.Named["office"] == "" || got.DurationSec != 10 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if info, _ := os.Stat(filepath.Join(dir, "settings.json")); info.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Logf("mode %v (umask dependent)", info.Mode())
	}
}

func TestHistoryCapAndClear(t *testing.T) {
	dir := t.TempDir()
	for i := range maxHistory + 5 {
		r := ookla.Result{Time: time.Unix(int64(i), 0).UTC(), Server: ookla.Server{ID: "1", Name: "x"}}
		if err := AppendHistory(dir, r); err != nil {
			t.Fatal(err)
		}
	}
	all, _ := LoadHistory(dir)
	if len(all) != maxHistory || all[0].Time.Unix() != 5 {
		t.Fatalf("len=%d first=%v", len(all), all[0].Time.Unix())
	}
	if err := ClearHistory(dir); err != nil {
		t.Fatal(err)
	}
	if err := ClearHistory(dir); err != nil {
		t.Fatal("clearing twice must not fail")
	}
	if all, _ := LoadHistory(dir); len(all) != 0 {
		t.Fatal("history not cleared")
	}
}

func TestCorruptSettingsReportError(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "settings.json"), []byte("{nope"), 0o600)
	if _, err := LoadSettings(dir); err == nil {
		t.Fatal("corrupt settings must be reported")
	}
}

func TestCSVEscapesFormulas(t *testing.T) {
	var b bytes.Buffer
	r := ookla.Result{Time: time.Unix(0, 0), Server: ookla.Server{ID: "9", Name: "=HYPERLINK(1)", Sponsor: "S"},
		Protocol: "tcp", Proxy: "none", Download: &ookla.Transfer{Mbps: 100.123}}
	if err := WriteCSV(&b, []ookla.Result{r}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if !strings.Contains(out, "'=HYPERLINK(1) - S") || !strings.Contains(out, "100.12") || strings.Count(out, "\n") != 2 {
		t.Fatalf("csv = %q", out)
	}
}
