package window

import (
	"fmt"
	"html/template"
	"slices"
	"strings"
	"time"
)

// Chart geometry, in SVG user units. The SVG stretches to the page width,
// so only the ratios matter; text is HTML laid over it.
const (
	chartW = 1000.0
	chartH = 240.0
	// chartTop leaves room above the tallest point.
	chartTop = 8.0
	// chartSeries is how many models get their own colour; the rest fold
	// into "Other".
	chartSeries = 3
)

// Pace is where the window ends up if use keeps its rate so far.
type Pace struct {
	Tokens int64
	// UsedPercent is the provider's figure scaled the same way, when it
	// reported one.
	UsedPercent *float64
}

// maxTickLabels is how many time labels fit under the chart.
const maxTickLabels = 8

// levels returns round token counts for gridlines below scale: multiples of
// 1, 2 or 5 times a power of ten, about four of them, never 0 or scale
// itself, so no level repeats a total shown elsewhere.
func levels(scale int64) []int64 {
	if scale < 4 {
		return nil
	}
	// The smallest round step that gives at most four levels.
	var step int64
	for mag := int64(1); step == 0; mag *= 10 {
		for _, m := range []int64{1, 2, 5} {
			if m*mag*4 >= scale {
				step = m * mag
				break
			}
		}
	}
	var out []int64
	for n := step; n < scale; n += step {
		out = append(out, n)
	}
	return out
}

// minPaceElapsed is the share of a window that must have passed before a
// pace is shown; earlier, one busy hour would project far past any limit.
const minPaceElapsed = 1.0 / 7

// Pace projects the total at the window end from the rate since its start.
// It is nil for a range, a window that has ended, or one too young to tell.
func (r Report) Pace() *Pace {
	span, elapsed := r.End.Sub(r.Start), r.GeneratedAt.Sub(r.Start)
	if r.Basis == BasisRange || span <= 0 || elapsed <= 0 || elapsed >= span || r.Total.Total <= 0 ||
		float64(elapsed) < float64(span)*minPaceElapsed {
		return nil
	}
	scale := float64(span) / float64(elapsed)
	p := Pace{Tokens: int64(float64(r.Total.Total) * scale)}
	if r.UsedPercent != nil {
		used := *r.UsedPercent * scale
		p.UsedPercent = &used
	}
	return &p
}

type cumLayer struct {
	Name   string
	Class  string
	Path   string
	Tokens int64
}

type cumTick struct {
	Label string
	Left  template.CSS
	X     string
}

// cumLevel is one horizontal gridline, labelled with a round token count.
type cumLevel struct {
	Label string
	Y     string
	Top   template.CSS
}

type cumHit struct {
	X, W  string
	Title string
}

type cumChart struct {
	Layers []cumLayer
	Ticks  []cumTick
	Hits   []cumHit
	// Scale is the token count at the top of the chart; Levels mark round
	// counts below it.
	Scale  int64
	Levels []cumLevel
	// NowX and NowLeft place the "now" marker; empty when now is outside
	// the window. FutureW is the width of the shaded rest of the window.
	NowX, FutureW string
	NowLeft       template.CSS
	// PacePath is the dashed projection from now to the window end.
	PacePath string
	Pace     *Pace
}

// cumulativeChart stacks each model's running total from the window start
// to its end. The part after now is left empty, with a dashed line where
// the current pace would take the total.
func cumulativeChart(r Report) cumChart {
	var c cumChart
	span := r.End.Sub(r.Start)
	if span <= 0 || len(r.steps) == 0 {
		return c
	}
	x := func(t time.Time) float64 {
		return min(max(float64(t.Sub(r.Start))/float64(span), 0), 1) * chartW
	}

	// Series: the busiest models by name, then everything else.
	var names []string
	for _, g := range r.ByModel {
		if len(names) < chartSeries {
			names = append(names, g.Name)
		}
	}
	other := len(r.ByModel) > chartSeries
	series := func(m map[string]int64) []int64 {
		out := make([]int64, len(names), len(names)+1)
		var rest int64
		for model, n := range m {
			i := slices.Index(names, model)
			if i < 0 {
				rest += n
				continue
			}
			out[i] += n
		}
		if other {
			out = append(out, rest)
		}
		return out
	}
	layers := len(names)
	if other {
		layers++
	}

	// Running totals at the end of each step, up to now.
	step := r.step
	last := r.End
	if r.GeneratedAt.Before(last) {
		last = r.GeneratedAt
	}
	xs := []float64{0}
	cum := [][]int64{make([]int64, layers)}
	running := make([]int64, layers)
	for i, m := range r.steps {
		at := r.Start.Add(time.Duration(i) * step)
		if !at.Before(last) {
			break
		}
		for k, n := range series(m) {
			running[k] += n
		}
		end := at.Add(step)
		if end.After(last) {
			end = last
		}
		xs = append(xs, x(end))
		cum = append(cum, append([]int64(nil), running...))
	}

	var total int64
	for _, n := range running {
		total += n
	}
	c.Scale = total
	if c.Pace = r.Pace(); c.Pace != nil {
		c.Scale = max(c.Scale, c.Pace.Tokens)
	}
	if c.Scale <= 0 {
		c.Scale = 1
	}
	y := func(n int64) float64 {
		return chartH - float64(n)/float64(c.Scale)*(chartH-chartTop)
	}
	for _, n := range levels(c.Scale) {
		c.Levels = append(c.Levels, cumLevel{
			Label: count(n),
			Y:     fmt.Sprintf("%.1f", y(n)),
			Top:   template.CSS(fmt.Sprintf("top:%.2f%%", y(n)/chartH*100)),
		})
	}

	// Stack bottom-up: the busiest model sits on the baseline.
	base := make([]int64, len(xs))
	for k := range layers {
		var b strings.Builder
		for i := range xs {
			cmd := 'L'
			if i == 0 {
				cmd = 'M'
			}
			fmt.Fprintf(&b, "%c%.1f %.1f", cmd, xs[i], y(base[i]+cum[i][k]))
		}
		for i := len(xs) - 1; i >= 0; i-- {
			fmt.Fprintf(&b, "L%.1f %.1f", xs[i], y(base[i]))
		}
		b.WriteString("Z")
		layer := cumLayer{Path: b.String(), Tokens: running[k], Class: fmt.Sprintf("s%d", k+1)}
		if k < len(names) {
			layer.Name = names[k]
		} else {
			layer.Name, layer.Class = "Other", "so"
		}
		c.Layers = append(c.Layers, layer)
		for i := range base {
			base[i] += cum[i][k]
		}
	}

	if r.GeneratedAt.After(r.Start) && r.GeneratedAt.Before(r.End) {
		nowX := x(r.GeneratedAt)
		c.NowX = fmt.Sprintf("%.1f", nowX)
		c.NowLeft = template.CSS(fmt.Sprintf("left:%.2f%%", nowX/chartW*100))
		c.FutureW = fmt.Sprintf("%.1f", chartW-nowX)
		if c.Pace != nil {
			c.PacePath = fmt.Sprintf("M%.1f %.1fL%.1f %.1f", nowX, y(total), chartW, y(c.Pace.Tokens))
		}
	}

	// Ticks and hover targets follow the report's day or hour buckets.
	// Long ranges label every few buckets so the labels do not collide.
	buckets, layout := r.buckets(), "15:04"
	if r.Daily != nil {
		layout = "Mon 2"
	}
	every := (len(buckets) + maxTickLabels - 1) / maxTickLabels
	var through int64
	for i, bucket := range buckets {
		bx := x(bucket.Start)
		next := r.End
		if i+1 < len(buckets) {
			next = buckets[i+1].Start
		}
		if i%every == 0 {
			c.Ticks = append(c.Ticks, cumTick{
				Label: bucket.Start.Format(layout),
				Left:  template.CSS(fmt.Sprintf("left:%.2f%%", bx/chartW*100)),
				X:     fmt.Sprintf("%.1f", bx),
			})
		}
		through += bucket.Tokens.Total
		title := fmt.Sprintf("%s to %s: %s tokens, %s so far",
			bucket.Start.Format("Jan 2 15:04"), next.Format("Jan 2 15:04"),
			count(bucket.Tokens.Total), count(through))
		if bucket.Start.After(r.GeneratedAt) {
			title = fmt.Sprintf("%s to %s: not yet", bucket.Start.Format("Jan 2 15:04"), next.Format("Jan 2 15:04"))
		}
		c.Hits = append(c.Hits, cumHit{X: fmt.Sprintf("%.1f", bx), W: fmt.Sprintf("%.1f", x(next)-bx), Title: title})
	}
	return c
}
