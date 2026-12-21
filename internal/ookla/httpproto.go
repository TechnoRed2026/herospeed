package ookla

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type httpConduit struct {
	base   string
	client *Client
}

func (h *httpConduit) name() string { return "http" }

func (h *httpConduit) request(ctx context.Context, path string, payload []byte) (*http.Response, error) {
	method, sep := http.MethodGet, "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	var body io.Reader
	if payload != nil {
		method, body = http.MethodPost, bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, h.base+path+sep+"x="+strconv.FormatInt(time.Now().UnixNano(), 10), body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cache-Control", "no-store, no-cache")
	req.Header.Set("Accept-Encoding", "identity")
	if payload != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := h.client.do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/html") ||
		(resp.Header.Get("Content-Encoding") != "" && resp.Header.Get("Content-Encoding") != "identity") {
		resp.Body.Close()
		return nil, errors.New("unexpected speed test response")
	}
	return resp, nil
}

func (h *httpConduit) latency(ctx context.Context, n int) ([]float64, error) {
	out := make([]float64, 0, n)
	// The first request pays for DNS, TCP and TLS; discard it.
	for i := 0; i <= n; i++ {
		start := time.Now()
		resp, err := h.request(ctx, "latency.txt", nil)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 1025))
		resp.Body.Close()
		ms := float64(time.Since(start)) / float64(time.Millisecond)
		if err != nil {
			return nil, err
		}
		if len(data) > 1024 || !bytes.HasPrefix(data, []byte("test=test")) {
			return nil, errors.New("incompatible latency response")
		}
		if i > 0 {
			out = append(out, math.Max(ms, 0))
		}
	}
	return out, nil
}

type countWriter func(int64)

func (c countWriter) Write(p []byte) (int, error) { c(int64(len(p))); return len(p), nil }

func (h *httpConduit) download(ctx context.Context, add func(int64)) error {
	for {
		resp, err := h.request(ctx, "random2000x2000.jpg", nil)
		if err != nil {
			return err
		}
		n, err := io.Copy(countWriter(add), io.LimitReader(resp.Body, 32<<20))
		resp.Body.Close()
		if err != nil {
			return err
		}
		if n == 0 {
			return errors.New("empty download response")
		}
	}
}

func (h *httpConduit) upload(ctx context.Context, add func(int64)) error {
	payload := fillPayload(512 << 10)
	copy(payload, "content1=")
	for {
		resp, err := h.request(ctx, "upload.php", payload)
		if err != nil {
			return err
		}
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		add(int64(len(payload)))
	}
}
