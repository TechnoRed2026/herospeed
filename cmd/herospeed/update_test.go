package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func releaseServer(t *testing.T, tag, script, sumOverride string) *httptest.Server {
	t.Helper()
	asset := fmt.Sprintf("herospeed_%s_%s.zip", runtime.GOOS, runtime.GOARCH)
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	w, _ := zw.Create("herospeed")
	w.Write([]byte(script))
	zw.Close()
	sum := sha256.Sum256(zbuf.Bytes())
	digest := hex.EncodeToString(sum[:])
	if sumOverride != "" {
		digest = sumOverride
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/latest", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintf(w, `{"tag_name":%q}`, tag) })
	mux.HandleFunc("/download/"+tag+"/checksums.txt", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s  %s\n%s  other.zip\n", digest, asset, strings.Repeat("0", 64))
	})
	mux.HandleFunc("/download/"+tag+"/"+asset, func(w http.ResponseWriter, r *http.Request) { w.Write(zbuf.Bytes()) })
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	oldBase, oldAPI, oldExe := releaseBase, latestAPI, executablePath
	releaseBase, latestAPI = s.URL, s.URL+"/latest"
	t.Cleanup(func() { releaseBase, latestAPI, executablePath = oldBase, oldAPI, oldExe })
	return s
}

func fakeExe(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "herospeed")
	os.WriteFile(exe, []byte("#!/bin/sh\necho old\n"), 0o755)
	executablePath = func() (string, error) { return exe, nil }
	return exe
}

func TestUpdateReplacesBinaryAfterChecks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as the fake release binary")
	}
	a, out, _ := testApp(t)
	releaseServer(t, "v9.9.9", "#!/bin/sh\necho 'herospeed 9.9.9 (test)'\n", "")
	exe := fakeExe(t)
	if err := a.update(context.Background(), []string{"--proxy", "none"}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(exe)
	if !strings.Contains(string(data), "9.9.9") || !strings.Contains(out.String(), "updated to v9.9.9") {
		t.Fatalf("exe = %q, out = %q", data, out)
	}
	if _, err := os.Stat(exe + ".new"); err == nil {
		t.Fatal("staging file left behind")
	}
}

func TestUpdateRefusesBadChecksumAndWrongVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake")
	}
	a, _, _ := testApp(t)
	releaseServer(t, "v9.9.9", "#!/bin/sh\necho 'herospeed 9.9.9 (test)'\n", strings.Repeat("a", 64))
	exe := fakeExe(t)
	err := a.update(context.Background(), []string{"--proxy", "none"})
	if err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("err = %v", err)
	}
	if data, _ := os.ReadFile(exe); !strings.Contains(string(data), "old") {
		t.Fatal("binary replaced despite checksum failure")
	}
	// A correct checksum but a binary that reports another version.
	releaseServer(t, "v9.9.9", "#!/bin/sh\necho 'herospeed 1.0.0 (test)'\n", "")
	exe = fakeExe(t)
	err = a.update(context.Background(), []string{"--proxy", "none"})
	if err == nil || !strings.Contains(err.Error(), "version check") {
		t.Fatalf("err = %v", err)
	}
	if data, _ := os.ReadFile(exe); !strings.Contains(string(data), "old") {
		t.Fatal("binary replaced despite version mismatch")
	}
}

func TestUpdateCheckAndUpToDate(t *testing.T) {
	a, out, _ := testApp(t)
	releaseServer(t, "v9.9.9", "x", "")
	fakeExe(t)
	if err := a.update(context.Background(), []string{"--check", "--proxy", "none"}); err != nil || !strings.Contains(out.String(), "v"+version+" -> v9.9.9") {
		t.Fatalf("check: %v %q", err, out)
	}
	out.Reset()
	releaseServer(t, "v"+version, "x", "")
	if err := a.update(context.Background(), []string{"--proxy", "none"}); err != nil || !strings.Contains(out.String(), "up to date") {
		t.Fatalf("up to date: %v %q", err, out)
	}
	if err := a.update(context.Background(), []string{"--tag", "latest; rm -rf /"}); err == nil {
		t.Fatal("a malformed tag must be rejected")
	}
}
