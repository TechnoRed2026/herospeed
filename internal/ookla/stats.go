package ookla

import (
	"math"
	"time"
)

type sample struct {
	t time.Duration
	b int64
}

// summarize turns cumulative byte samples into a rate. The first fifth of the
// window (at most two seconds) is discarded as TCP ramp-up when the phase is
// long enough to afford it.
func summarize(samples []sample, dur time.Duration) Transfer {
	if len(samples) < 2 {
		return Transfer{}
	}
	end := samples[len(samples)-1]
	warm := time.Duration(0)
	if dur >= 3*time.Second {
		warm = min(dur/5, 2*time.Second)
	}
	start := samples[0]
	for _, s := range samples {
		if s.t >= warm {
			start = s
			break
		}
	}
	if end.t <= start.t {
		start = samples[0]
	}
	out := Transfer{Bytes: end.b, Seconds: end.t.Seconds()}
	if span := (end.t - start.t).Seconds(); span > 0 {
		out.Mbps = float64(end.b-start.b) * 8 / span / 1e6
	}
	edge := samples[0]
	for _, s := range samples[1:] {
		if s.t-edge.t >= 500*time.Millisecond {
			out.Series = append(out.Series, float64(s.b-edge.b)*8/(s.t-edge.t).Seconds()/1e6)
			edge = s
		}
	}
	// Peak: best window of about one second.
	win := time.Second
	if end.t < win {
		win = end.t
	}
	j := 0
	for i := range samples {
		for j < i && samples[i].t-samples[j+1].t >= win {
			j++
		}
		if span := samples[i].t - samples[j].t; span >= win*9/10 && span > 0 {
			if v := float64(samples[i].b-samples[j].b) * 8 / span.Seconds() / 1e6; v > out.PeakMbps {
				out.PeakMbps = v
			}
		}
	}
	if out.PeakMbps < out.Mbps {
		out.PeakMbps = out.Mbps
	}
	return out
}

func latency(ms []float64) Latency {
	if len(ms) == 0 {
		return Latency{}
	}
	l := Latency{Min: ms[0], Max: ms[0]}
	var sum, delta float64
	for i, v := range ms {
		sum += v
		l.Min, l.Max = math.Min(l.Min, v), math.Max(l.Max, v)
		if i > 0 {
			delta += math.Abs(v - ms[i-1])
		}
	}
	l.Avg = sum / float64(len(ms))
	if len(ms) > 1 {
		l.Jitter = delta / float64(len(ms)-1)
	}
	return l
}
