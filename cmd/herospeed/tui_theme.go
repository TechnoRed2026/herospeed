package main

import (
	"fmt"
	"math"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/lucasb-eyer/go-colorful"
)

// theme holds styles plus the raw hex colours the area chart blends.
type theme struct {
	dark                                         bool
	bg                                           string
	downHex, upHex                               string
	text, dim, faint, down, up, accent           lipgloss.Style
	ok, warn, bad, bold, brand                   lipgloss.Style
	bar, pill, row, key, keyDim, errBox, notices lipgloss.Style
	cache                                        map[string]lipgloss.Style
}

func newTheme() theme {
	dark := lipgloss.HasDarkBackground()
	pick := func(d, l string) string {
		if dark {
			return d
		}
		return l
	}
	fg := func(hex string) lipgloss.Style { return lipgloss.NewStyle().Foreground(lipgloss.Color(hex)) }
	t := theme{dark: dark, cache: map[string]lipgloss.Style{}}
	t.bg = pick("#0d0d14", "#fafafc")
	t.downHex, t.upHex = pick("#22d3ee", "#0891b2"), pick("#f472b6", "#be185d")
	surface, lift := pick("#1a1a26", "#ececf3"), pick("#2a2a40", "#dcdcf0")
	t.text = fg(pick("#e5e7f0", "#1f2033"))
	t.dim = fg(pick("#8b8fa3", "#6b6f85"))
	t.faint = fg(pick("#5b5f73", "#9ea2b5"))
	t.down, t.up = fg(t.downHex), fg(t.upHex)
	t.accent = fg(pick("#a78bfa", "#6d28d9"))
	t.ok, t.warn, t.bad = fg(pick("#4ade80", "#15803d")), fg(pick("#fbbf24", "#b45309")), fg(pick("#f87171", "#b91c1c"))
	t.bold = lipgloss.NewStyle().Bold(true)
	t.brand = fg(pick("#e879f9", "#a21caf")).Bold(true)
	t.bar = lipgloss.NewStyle().Background(lipgloss.Color(surface)).Foreground(lipgloss.Color(pick("#8b8fa3", "#6b6f85")))
	t.pill = lipgloss.NewStyle().Background(lipgloss.Color(pick("#3b2f7a", "#d8ccff"))).Foreground(lipgloss.Color(pick("#e9e4ff", "#2e1065"))).Bold(true)
	t.row = lipgloss.NewStyle().Background(lipgloss.Color(lift))
	t.key = t.accent.Bold(true)
	t.keyDim = t.dim
	t.errBox = t.bad
	t.notices = t.warn
	return t
}

// mix blends two hex colours; amount is the share of b.
func mix(a, b string, amount float64) string {
	ca, _ := colorful.Hex(a)
	cb, _ := colorful.Hex(b)
	return ca.BlendLab(cb, math.Max(0, math.Min(1, amount))).Clamped().Hex()
}

// fgHex returns a cached foreground style for hex.
func (t *theme) fgHex(hex string) lipgloss.Style {
	if s, ok := t.cache[hex]; ok {
		return s
	}
	s := lipgloss.NewStyle().Foreground(lipgloss.Color(hex))
	t.cache[hex] = s
	return s
}

func vis(s string) int { return lipgloss.Width(s) }

func padVis(s string, w int) string {
	if n := vis(s); n < w {
		return s + strings.Repeat(" ", w-n)
	}
	return s
}

func center(s string, w int) string {
	if n := vis(s); n < w {
		l := (w - n) / 2
		return strings.Repeat(" ", l) + s
	}
	return s
}

func rightAlign(left, right string, w int) string {
	gap := w - vis(left) - vis(right)
	if gap < 1 {
		gap = 1
	}
	return left + strings.Repeat(" ", gap) + right
}

var bigFont = map[rune][3]string{
	'0': {"█▀█", "█ █", "▀▀▀"}, '1': {"▄█ ", " █ ", "▄█▄"}, '2': {"▀▀█", "█▀▀", "▀▀▀"},
	'3': {"▀▀█", " ▀█", "▄▄█"}, '4': {"█ █", "▀▀█", "  ▀"}, '5': {"█▀▀", "▀▀█", "▄▄█"},
	'6': {"█▀▀", "█▀█", "▀▀▀"}, '7': {"▀▀█", "  █", "  ▀"}, '8': {"█▀█", "█▀█", "▀▀▀"},
	'9': {"█▀█", "▀▀█", "  ▀"}, '.': {" ", " ", "▄"}, '-': {"   ", "▀▀▀", "   "}, ' ': {" ", " ", " "},
}

// bigNumber renders text three rows tall; ascii mode returns one plain row.
func bigNumber(text string, ascii bool) []string {
	if ascii {
		return []string{text}
	}
	rows := [3]strings.Builder{}
	for _, r := range text {
		g, ok := bigFont[r]
		if !ok {
			g = bigFont['-']
		}
		for i := range rows {
			rows[i].WriteString(g[i])
			rows[i].WriteByte(' ')
		}
	}
	return []string{rows[0].String(), rows[1].String(), rows[2].String()}
}

// niceCeil rounds up to 1, 2, 2.5 or 5 times a power of ten.
func niceCeil(v float64) float64 {
	if v <= 1 {
		return 1
	}
	p := math.Pow(10, math.Floor(math.Log10(v)))
	for _, m := range []float64{1, 1.2, 1.5, 2, 2.5, 3, 4, 5, 6, 8, 10} {
		if v <= m*p {
			return m * p
		}
	}
	return 10 * p
}

func axisLabel(v float64) string {
	if v >= 1000 {
		return fmt.Sprintf("%.3gG", v/1000)
	}
	return fmt.Sprintf("%.4g", v)
}

// area draws vals on a time axis of total slots into w columns and h rows.
// Each column is brightest at its crest and fades toward the baseline.
func (t *theme) area(vals []float64, total, w, h int, top float64, baseHex string, ascii bool) []string {
	rows := make([][]string, h)
	for i := range rows {
		rows[i] = make([]string, w)
		for j := range rows[i] {
			rows[i][j] = " "
		}
	}
	for c := 0; c < w; c++ {
		lo, hi := c*total/w, (c+1)*total/w
		if hi <= lo {
			hi = lo + 1
		}
		if lo >= len(vals) {
			break
		}
		var avg float64
		if len(vals) == total && total < w && total > 1 {
			// Fewer samples than columns: interpolate so the line is smooth.
			pos := (float64(c)+0.5)*float64(total)/float64(w) - 0.5
			i := int(math.Floor(pos))
			frac := pos - float64(i)
			a, b := vals[max(i, 0)], vals[min(i+1, len(vals)-1)]
			avg = a + (b-a)*math.Max(frac, 0)
		} else {
			var sum float64
			n := 0
			for i := lo; i < hi && i < len(vals); i++ {
				sum += vals[i]
				n++
			}
			avg = sum / float64(n)
		}
		eighths := int(math.Round(avg / top * float64(h) * 8))
		eighths = max(0, min(eighths, h*8))
		if eighths == 0 {
			eighths = 1
		}
		crest := h - (eighths+7)/8
		for r := h - 1; r >= crest; r-- {
			fill := max(0, min(eighths-(h-1-r)*8, 8))
			if fill <= 0 {
				continue
			}
			depth := float64(r-crest) / float64(max(h, 1))
			hex := mix(t.bg, baseHex, 1-0.62*depth)
			ch := string(blocks[fill-1])
			if ascii {
				ch = "#"
				if fill < 5 {
					ch = "."
				}
			}
			rows[r][c] = t.fgHex(hex).Render(ch)
		}
	}
	out := make([]string, h)
	for i, r := range rows {
		out[i] = strings.Join(r, "")
	}
	return out
}
