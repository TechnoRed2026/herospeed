package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Variables so tests can point the updater at a local server.
var (
	releaseBase    = "https://github.com/TechnoRed2026/herospeed/releases"
	latestAPI      = "https://api.github.com/repos/TechnoRed2026/herospeed/releases/latest"
	executablePath = os.Executable
)

var tagPattern = regexp.MustCompile(`^v(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

func (a *app) update(ctx context.Context, args []string) error {
	f := a.flags("update")
	var check bool
	var tag, prox string
	f.BoolVar(&check, "check", false, "")
	f.StringVar(&tag, "tag", "", "")
	f.StringVar(&prox, "proxy", "", "")
	if err := parse(f, args); err != nil {
		return err
	}
	if tag != "" && !tagPattern.MatchString(tag) {
		return errors.New("--tag must look like v1.2.3")
	}
	_ = a.load() // proxy settings are optional here
	cfg := a.settings.Proxy
	client, err := cfg.Client(prox)
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()

	latest := tag
	if latest == "" {
		if latest, err = latestTag(ctx, client); err != nil {
			return err
		}
	}
	current := "v" + version
	switch {
	case tag == "" && latest == current:
		fmt.Fprintf(a.out, "herospeed %s is up to date\n", version)
		return nil
	case check:
		fmt.Fprintf(a.out, "update available: %s -> %s\n", current, latest)
		return nil
	}
	exe, err := executablePath()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	asset := fmt.Sprintf("herospeed_%s_%s.zip", runtime.GOOS, runtime.GOARCH)
	base := releaseBase + "/download/" + latest
	fmt.Fprintf(a.out, "downloading %s %s...\n", latest, asset)
	sums, err := fetch(ctx, client, base+"/checksums.txt", 1<<20)
	if err != nil {
		return err
	}
	want := ""
	for _, line := range strings.Split(string(sums), "\n") {
		if fs := strings.Fields(line); len(fs) == 2 && fs[1] == asset && len(fs[0]) == 64 {
			want = fs[0]
		}
	}
	if _, err := hex.DecodeString(want); err != nil || want == "" {
		return errors.New("missing or invalid checksum for this platform")
	}
	archive, err := fetch(ctx, client, base+"/"+asset, 128<<20)
	if err != nil {
		return err
	}
	if sum := sha256.Sum256(archive); hex.EncodeToString(sum[:]) != want {
		return errors.New("SHA-256 mismatch; refusing to install")
	}
	bin, err := extract(archive)
	if err != nil {
		return err
	}
	staged := exe + ".new"
	if err := os.WriteFile(staged, bin, 0o755); err != nil {
		return fmt.Errorf("cannot stage update next to %s: %w", exe, err)
	}
	defer os.Remove(staged)
	vctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(vctx, staged, "version").Output()
	if err != nil || !strings.HasPrefix(string(out), "herospeed "+strings.TrimPrefix(latest, "v")+" ") {
		return errors.New("downloaded binary failed its version check; keeping the current one")
	}
	if runtime.GOOS == "windows" {
		// A running .exe can be renamed but not overwritten.
		old := exe + ".old"
		os.Remove(old)
		if err := os.Rename(exe, old); err != nil {
			return err
		}
		if err := os.Rename(staged, exe); err != nil {
			os.Rename(old, exe)
			return err
		}
	} else if err := os.Rename(staged, exe); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "updated to %s\n", latest)
	return nil
}

func fetch(ctx context.Context, c *http.Client, url string, limit int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "github.com/TechnoRed2026/herospeed/"+version)
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: HTTP %d", url, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("download too large")
	}
	return data, nil
}

func latestTag(ctx context.Context, c *http.Client) (string, error) {
	data, err := fetch(ctx, c, latestAPI, 1<<20)
	if err != nil {
		return "", fmt.Errorf("cannot look up the latest release: %w", err)
	}
	var rel struct {
		Tag string `json:"tag_name"`
	}
	if err := json.Unmarshal(data, &rel); err != nil || !tagPattern.MatchString(rel.Tag) {
		return "", errors.New("unexpected release information")
	}
	return rel.Tag, nil
}

func extract(archive []byte) ([]byte, error) {
	zr, err := zip.NewReader(strings.NewReader(string(archive)), int64(len(archive)))
	if err != nil {
		return nil, err
	}
	name := "herospeed"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, f := range zr.File {
		if f.Name != name {
			continue
		}
		if f.UncompressedSize64 > 128<<20 {
			break
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return io.ReadAll(io.LimitReader(rc, 128<<20))
	}
	return nil, errors.New("invalid release archive")
}
