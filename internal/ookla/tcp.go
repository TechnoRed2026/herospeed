package ookla

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

// errProtocol marks a server that answered, but not like an Ookla TCP server.
var errProtocol = errors.New("not an Ookla TCP speed test endpoint")

type tcpConduit struct {
	host string
	dial func(ctx context.Context, network, address string) (net.Conn, error)
}

func (t *tcpConduit) name() string { return "tcp" }

type tconn struct {
	net.Conn
	r    *bufio.Reader
	stop func() bool
}

func (c *tconn) Close() error {
	c.stop()
	return c.Conn.Close()
}

func (c *tconn) line() (string, error) {
	b, err := c.r.ReadSlice('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(b), "\r\n"), nil
}

// open connects and performs the HI/HELLO handshake. The connection is closed
// when ctx ends.
func (t *tcpConduit) open(ctx context.Context) (*tconn, error) {
	dctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	raw, err := t.dial(dctx, "tcp", t.host)
	if err != nil {
		return nil, err
	}
	c := &tconn{Conn: raw, r: bufio.NewReaderSize(raw, 256<<10)}
	c.stop = context.AfterFunc(ctx, func() { raw.Close() })
	raw.SetDeadline(time.Now().Add(8 * time.Second))
	if _, err := io.WriteString(raw, "HI\n"); err != nil {
		c.Close()
		return nil, err
	}
	hello, err := c.line()
	if err != nil || !strings.HasPrefix(hello, "HELLO") {
		c.Close()
		if err == nil || errors.Is(err, io.EOF) || errors.Is(err, bufio.ErrBufferFull) {
			err = errProtocol
		}
		return nil, err
	}
	raw.SetDeadline(time.Time{})
	return c, nil
}

func (t *tcpConduit) latency(ctx context.Context, n int) ([]float64, error) {
	c, err := t.open(ctx)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	out := make([]float64, 0, n)
	for range n {
		c.SetDeadline(time.Now().Add(4 * time.Second))
		start := time.Now()
		if _, err := fmt.Fprintf(c, "PING %d\n", start.UnixMilli()); err != nil {
			return nil, err
		}
		reply, err := c.line()
		if err != nil {
			return nil, err
		}
		if !strings.HasPrefix(reply, "PONG") {
			return nil, errProtocol
		}
		out = append(out, float64(time.Since(start))/float64(time.Millisecond))
	}
	return out, nil
}

const (
	tcpMinChunk = 256 << 10
	tcpMaxDown  = 16 << 20
	tcpMaxUp    = 2 << 20
)

func (t *tcpConduit) download(ctx context.Context, add func(int64)) error {
	c, err := t.open(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	buf := make([]byte, 128<<10)
	for size := int64(tcpMinChunk * 4); ; size = min(size*2, tcpMaxDown) {
		if _, err := fmt.Fprintf(c, "DOWNLOAD %d\n", size); err != nil {
			return err
		}
		for left := size; left > 0; {
			n, err := c.r.Read(buf[:min(int64(len(buf)), left)])
			if n > 0 {
				add(int64(n))
				left -= int64(n)
			}
			if err != nil {
				return err
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

func (t *tcpConduit) upload(ctx context.Context, add func(int64)) error {
	c, err := t.open(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	payload := fillPayload(tcpMaxUp)
	for size := int64(tcpMinChunk / 2); ; size = min(size*2, tcpMaxUp) {
		head := fmt.Sprintf("UPLOAD %d 0\n", size)
		body := payload[:size-int64(len(head))]
		body[len(body)-1] = '\n'
		c.SetDeadline(time.Now().Add(30 * time.Second))
		if _, err := io.WriteString(c, head); err != nil {
			return err
		}
		if _, err := c.Write(body); err != nil {
			return err
		}
		reply, err := c.line()
		if err != nil {
			return err
		}
		if !strings.HasPrefix(reply, "OK") {
			return errProtocol
		}
		add(size)
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

// fillPayload returns n bytes of printable pseudo-random data. The server only
// counts bytes, so cheap data is fine, but all-zero payloads can be squeezed by
// compressing middleboxes.
func fillPayload(n int) []byte {
	b := make([]byte, n)
	x := uint64(time.Now().UnixNano()) | 1
	for i := range b {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		b[i] = 'a' + byte(x%26)
	}
	return b
}
