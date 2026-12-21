package main

import (
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

// speed formats a rate given in Mbps. unit is "mbps" (bits) or "MBps" (bytes).
func speed(mbps float64, unit string) string {
	if unit == "MBps" {
		v := mbps / 8
		if v >= 1000 {
			return fmt.Sprintf("%.2f GB/s", v/1000)
		}
		return fmt.Sprintf("%.2f MB/s", v)
	}
	if mbps >= 1000 {
		return fmt.Sprintf("%.2f Gbps", mbps/1000)
	}
	if mbps >= 100 {
		return fmt.Sprintf("%.1f Mbps", mbps)
	}
	return fmt.Sprintf("%.2f Mbps", mbps)
}

func ms(v float64) string {
	if v >= 100 {
		return fmt.Sprintf("%.0f ms", v)
	}
	return fmt.Sprintf("%.1f ms", v)
}

func bytesText(n int64) string {
	const k = 1024.0
	v := float64(n)
	for _, u := range []string{"B", "KiB", "MiB", "GiB"} {
		if v < k || u == "GiB" {
			if u == "B" {
				return fmt.Sprintf("%d B", n)
			}
			return fmt.Sprintf("%.1f %s", v, u)
		}
		v /= k
	}
	return ""
}

var blocks = []rune("▁▂▃▄▅▆▇█")

// spark draws values as one row of block characters, scaled to their maximum.
func spark(vals []float64, width int, ascii bool) string {
	if width <= 0 || len(vals) == 0 {
		return strings.Repeat(" ", max(width, 0))
	}
	if len(vals) > width {
		// Average neighbours so a long series keeps its shape.
		out := make([]float64, width)
		for i := range out {
			lo, hi := i*len(vals)/width, (i+1)*len(vals)/width
			if hi <= lo {
				hi = lo + 1
			}
			var sum float64
			for _, v := range vals[lo:hi] {
				sum += v
			}
			out[i] = sum / float64(hi-lo)
		}
		vals = out
	}
	top := 0.0
	for _, v := range vals {
		top = math.Max(top, v)
	}
	var b strings.Builder
	for _, v := range vals {
		i := 0
		if top > 0 {
			i = int(math.Round(v / top * float64(len(blocks)-1)))
		}
		i = max(0, min(i, len(blocks)-1))
		if ascii {
			b.WriteByte(" .:-=+*#"[i])
		} else {
			b.WriteRune(blocks[i])
		}
	}
	return b.String() + strings.Repeat(" ", max(0, width-len(vals)))
}

// meter draws a progress bar with eighth-block precision.
func meter(frac float64, width int, ascii bool) string {
	frac = math.Max(0, math.Min(1, frac))
	if width <= 0 {
		return ""
	}
	if ascii {
		n := int(frac * float64(width))
		return strings.Repeat("#", n) + strings.Repeat("-", width-n)
	}
	eighths := int(math.Round(frac * float64(width) * 8))
	full, part := eighths/8, eighths%8
	s := strings.Repeat("█", full)
	if part > 0 && full < width {
		s += string([]rune(" ▏▎▍▌▋▊▉")[part])
		full++
	}
	return s + strings.Repeat(" ", width-full)
}

func trunc(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= w {
		return s
	}
	r := []rune(s)
	if w == 1 {
		return "…"
	}
	return string(r[:w-1]) + "…"
}

func pad(s string, w int) string {
	if n := utf8.RuneCountInString(s); n < w {
		return s + strings.Repeat(" ", w-n)
	}
	return s
}

func rpad(s string, w int) string {
	if n := utf8.RuneCountInString(s); n < w {
		return strings.Repeat(" ", w-n) + s
	}
	return s
}

func ago(t time.Time, now time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return t.Local().Format("Jan 2 15:04")
}
