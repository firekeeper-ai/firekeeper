package window

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/session"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
)

// The previous window ends where the current one, set by the provider's
// reset, begins; the provider's used figure is the current window's only.
func TestBuildPreviousWindowFollowsReset(t *testing.T) {
	reset := now.Add(2 * 24 * time.Hour)
	current := reset.Add(-PeriodWeek.Length())
	*shared = fakeSource{
		metas: []session.Meta{{ID: "s", Title: "S"}},
		events: map[string][]transcript.Event{"s": {
			ev(current.Add(-PeriodWeek.Length()-time.Minute), transcript.RoleAssistant, "m1", 999, 0, 0), // two back
			ev(current.Add(-PeriodWeek.Length()), transcript.RoleAssistant, "m1", 7, 0, 0),               // first instant
			ev(current.Add(-time.Second), transcript.RoleAssistant, "m1", 3, 0, 0),
			ev(current, transcript.RoleAssistant, "m1", 500, 0, 0), // current window
		}},
	}
	used := 40.0
	report, err := Build(context.Background(), now, Options{
		Provider: transcript.ProviderClaude, Period: PeriodWeek, ResetsAt: reset, UsedPercent: &used, Previous: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !report.End.Equal(current) || !report.Start.Equal(current.Add(-PeriodWeek.Length())) || report.Basis != BasisLimits {
		t.Fatalf("bounds %v to %v (%s)", report.Start, report.End, report.Basis)
	}
	if report.Total.Total != 10 || report.UsedPercent != nil || report.Previous != 1 || len(report.Notes) != 1 {
		t.Fatalf("total %d used %v previous %d notes %v", report.Total.Total, report.UsedPercent, report.Previous, report.Notes)
	}
	if report.Pace() != nil {
		t.Fatal("an ended window has no pace")
	}
	var buf bytes.Buffer
	WriteText(&buf, report)
	if !strings.Contains(buf.String(), "previous weekly window") || strings.Contains(buf.String(), "at this pace") {
		t.Fatalf("text: %s", buf.String())
	}
	buf.Reset()
	if err := WriteHTML(&buf, report); err != nil || !strings.Contains(buf.String(), "previous weekly window") || strings.Contains(buf.String(), ">now<") {
		t.Fatalf("html: %v", err)
	}
}

// A negative Previous is the current window, not a later one.
func TestBuildNegativePreviousIsCurrent(t *testing.T) {
	*shared = fakeSource{}
	report, err := Build(context.Background(), now, Options{Provider: transcript.ProviderClaude, Previous: -3})
	if err != nil {
		t.Fatal(err)
	}
	if report.Previous != 0 || !report.End.Equal(now) {
		t.Fatalf("previous %d end %v", report.Previous, report.End)
	}
}

func TestPace(t *testing.T) {
	used := 20.0
	base := Report{Start: now, End: now.Add(7 * 24 * time.Hour), Total: Tokens{Total: 100}, UsedPercent: &used}
	for _, test := range []struct {
		name    string
		at      time.Time
		total   int64
		tokens  int64
		percent float64
	}{
		{"halfway doubles", now.Add(84 * time.Hour), 100, 200, 40},
		{"too early", now.Add(time.Hour), 100, -1, 0},
		{"ended", now.Add(8 * 24 * time.Hour), 100, -1, 0},
		{"before start", now.Add(-time.Hour), 100, -1, 0},
		{"no tokens", now.Add(84 * time.Hour), 0, -1, 0},
	} {
		r := base
		r.GeneratedAt, r.Total.Total = test.at, test.total
		p := r.Pace()
		if test.tokens < 0 {
			if p != nil {
				t.Errorf("%s: pace %+v, want none", test.name, p)
			}
			continue
		}
		if p == nil || p.Tokens != test.tokens || p.UsedPercent == nil || *p.UsedPercent != test.percent {
			t.Errorf("%s: pace %+v", test.name, p)
		}
	}
	r := base
	r.GeneratedAt, r.UsedPercent = now.Add(84*time.Hour), nil
	if p := r.Pace(); p == nil || p.UsedPercent != nil {
		t.Fatalf("pace without a provider figure: %+v", p)
	}
}

// The chart stacks the busiest models and folds the rest into Other, runs
// up to now, and projects the pace to the window end.
func TestCumulativeChart(t *testing.T) {
	reset := now.Add(3 * 24 * time.Hour)
	at := now.Add(-2 * 24 * time.Hour)
	*shared = fakeSource{
		metas: []session.Meta{{ID: "s"}},
		events: map[string][]transcript.Event{"s": {
			ev(at, transcript.RoleAssistant, "a", 400, 0, 0),
			ev(at, transcript.RoleAssistant, "b", 300, 0, 0),
			ev(at.Add(time.Hour), transcript.RoleAssistant, "c", 200, 0, 0),
			ev(at.Add(2*time.Hour), transcript.RoleAssistant, "d", 60, 0, 0),
			ev(at.Add(3*time.Hour), transcript.RoleAssistant, "e", 40, 0, 0),
		}},
	}
	report, err := Build(context.Background(), now, Options{Provider: transcript.ProviderClaude, Period: PeriodWeek, ResetsAt: reset})
	if err != nil {
		t.Fatal(err)
	}
	c := cumulativeChart(report)
	var names []string
	var sum int64
	for _, l := range c.Layers {
		names = append(names, l.Name+":"+l.Class)
		sum += l.Tokens
		if !strings.HasPrefix(l.Path, "M0.0 240.0") || !strings.HasSuffix(l.Path, "Z") {
			t.Errorf("%s path %q", l.Name, l.Path)
		}
	}
	if got := strings.Join(names, ","); got != "a:s1,b:s2,c:s3,Other:so" || sum != 1000 {
		t.Fatalf("layers %s sum %d", got, sum)
	}
	// Four of seven days have passed: the pace is 1000 * 7/4.
	if c.Pace == nil || c.Pace.Tokens != 1750 || c.Scale != 1750 || c.PacePath == "" {
		t.Fatalf("pace %+v scale %d path %q", c.Pace, c.Scale, c.PacePath)
	}
	if c.NowX != "571.4" || c.FutureW != "428.6" || len(c.Ticks) != 7 || len(c.Hits) != 7 {
		t.Fatalf("now %s future %s ticks %d hits %d", c.NowX, c.FutureW, len(c.Ticks), len(c.Hits))
	}
	if !strings.Contains(c.Hits[2].Title, "1,000 tokens, 1,000 so far") || !strings.Contains(c.Hits[6].Title, "not yet") {
		t.Fatalf("hits %+v", c.Hits)
	}
	var buf bytes.Buffer
	if err := WriteHTML(&buf, report); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Through the window", `class="l s1"`, `class="pace"`, ">now<", "at this pace: 1,750 by reset", "Pace at reset"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("html lacks %q", want)
		}
	}
}

// An empty window, or a report built without Build, draws no chart.
func TestCumulativeChartEmpty(t *testing.T) {
	if c := cumulativeChart(Report{}); c.Layers != nil || c.Ticks != nil {
		t.Fatalf("zero report: %+v", c)
	}
	*shared = fakeSource{}
	report, err := Build(context.Background(), now, Options{Provider: transcript.ProviderClaude})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := WriteHTML(&buf, report); err != nil || strings.Contains(buf.String(), "Through the window") {
		t.Fatalf("empty window drew a chart: %v", err)
	}
}
