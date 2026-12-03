package window

import (
	"bytes"
	"context"
	"strconv"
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
	for _, want := range []string{"Running total", `class="l s1"`, `class="pace"`, ">now<", "at this pace: 1,750 by reset", "Pace at reset"} {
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
	if err := WriteHTML(&buf, report); err != nil || strings.Contains(buf.String(), "Running total") {
		t.Fatalf("empty window drew a chart: %v", err)
	}
}

func TestParseQuota(t *testing.T) {
	for _, test := range []struct {
		in     string
		period Period
		back   int
	}{
		{"5h", PeriodFiveHour, 0}, {"week", PeriodWeek, 0}, {"week:1", PeriodWeek, 1}, {"5h:12", PeriodFiveHour, 12}, {"week:0", PeriodWeek, 0},
	} {
		p, n, err := ParseQuota(test.in)
		if err != nil || p != test.period || n != test.back {
			t.Errorf("%q: %q %d %v", test.in, p, n, err)
		}
	}
	for _, bad := range []string{"", "month", "week:", "week-1", "week:-1", "week:+1", "week:01", "week:x", "Week", ":1", "week:1:2", "week:99999999999999999999"} {
		if _, _, err := ParseQuota(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func FuzzParseQuota(f *testing.F) {
	for _, seed := range []string{"week", "5h:3", "week:-1", ""} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, s string) {
		p, n, err := ParseQuota(s)
		if err != nil {
			return
		}
		if (p != PeriodWeek && p != PeriodFiveHour) || n < 0 {
			t.Fatalf("%q: %q %d", s, p, n)
		}
	})
}

// An event stamped after now (a skewed clock) counts nowhere: not in the
// totals, the chart, its hover titles or the pace.
func TestBuildLeavesOutFutureEvents(t *testing.T) {
	reset := now.Add(3 * 24 * time.Hour)
	*shared = fakeSource{
		metas: []session.Meta{{ID: "s"}},
		events: map[string][]transcript.Event{"s": {
			ev(now.Add(-2*24*time.Hour), transcript.RoleAssistant, "a", 100, 0, 0),
			ev(now.Add(time.Hour), transcript.RoleAssistant, "a", 5000, 0, 0),
		}},
	}
	report, err := Build(context.Background(), now, Options{Provider: transcript.ProviderClaude, Period: PeriodWeek, ResetsAt: reset})
	if err != nil {
		t.Fatal(err)
	}
	if report.Total.Total != 100 || report.Sessions[0].LastAt.After(now) {
		t.Fatalf("total %d last %v", report.Total.Total, report.Sessions[0].LastAt)
	}
	c := cumulativeChart(report)
	if c.Layers[0].Tokens != 100 || c.Pace == nil || c.Pace.Tokens != 175 {
		t.Fatalf("layer %d pace %+v", c.Layers[0].Tokens, c.Pace)
	}
	for _, h := range c.Hits {
		if strings.Contains(h.Title, "5,") {
			t.Fatalf("hover counts the future event: %q", h.Title)
		}
	}
}

// Model names come from transcripts, so the legend and hover titles escape
// them.
func TestCumulativeChartEscapesModelNames(t *testing.T) {
	*shared = fakeSource{
		metas: []session.Meta{{ID: "s"}},
		events: map[string][]transcript.Event{"s": {
			ev(now.Add(-time.Hour), transcript.RoleAssistant, `<script>alert("m")</script>`, 10, 0, 0),
		}},
	}
	report, err := Build(context.Background(), now, Options{Provider: transcript.ProviderClaude})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := WriteHTML(&buf, report); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "<script>") || !strings.Contains(buf.String(), "&lt;script&gt;") {
		t.Fatal("model name not escaped")
	}
}

// A range is not a quota window: no pace, no quota wording, and its chart
// stays within maxChartSteps however long it is. Ranges past MaxRange fail.
func TestBuildRange(t *testing.T) {
	*shared = fakeSource{
		metas: []session.Meta{{ID: "s"}},
		events: map[string][]transcript.Event{"s": {
			ev(now.Add(-40*24*time.Hour), transcript.RoleAssistant, "a", 10, 0, 0),
			ev(now.Add(-time.Hour), transcript.RoleAssistant, "a", 20, 0, 0),
		}},
	}
	used := 50.0
	report, err := Build(context.Background(), now, Options{
		Provider: transcript.ProviderClaude, Start: now.Add(-MaxRange + 24*time.Hour), End: now.Add(24 * time.Hour), UsedPercent: &used,
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.Basis != BasisRange || report.Period != "" || report.UsedPercent != nil || report.Total.Total != 30 ||
		len(report.Daily) != 92 || report.Hourly != nil || len(report.steps) > maxChartSteps || report.Pace() != nil {
		t.Fatalf("basis %s period %q used %v total %d daily %d steps %d", report.Basis, report.Period, report.UsedPercent, report.Total.Total, len(report.Daily), len(report.steps))
	}
	c := cumulativeChart(report)
	if len(c.Ticks) > maxTickLabels || c.PacePath != "" {
		t.Fatalf("ticks %d pace %q", len(c.Ticks), c.PacePath)
	}
	var buf bytes.Buffer
	if err := WriteHTML(&buf, report); err != nil || !strings.Contains(buf.String(), "usage range") || strings.Contains(buf.String(), "reset") ||
		!strings.Contains(buf.String(), `class="chart dense"`) {
		t.Fatalf("html: %v", err)
	}
	if _, err := Build(context.Background(), now, Options{Provider: transcript.ProviderClaude, Start: now.Add(-MaxRange - time.Hour), End: now}); err == nil {
		t.Fatal("over-long range built")
	}
	// A short range breaks down by hour.
	report, err = Build(context.Background(), now, Options{Provider: transcript.ProviderClaude, Start: now.Add(-6 * time.Hour), End: now})
	if err != nil || len(report.Hourly) != 6 || report.Daily != nil {
		t.Fatalf("short range: hourly %d daily %d %v", len(report.Hourly), len(report.Daily), err)
	}
}

func TestLevels(t *testing.T) {
	for scale, want := range map[int64]string{
		0: "", 3: "", 4: "1,2,3", 10: "5", 1750: "500,1000,1500", 157_106_911: "50000000,100000000,150000000",
	} {
		var got []string
		for _, n := range levels(scale) {
			got = append(got, strconv.FormatInt(n, 10))
		}
		if strings.Join(got, ",") != want {
			t.Errorf("levels(%d) = %v, want %s", scale, got, want)
		}
	}
}

func TestChartStepBounded(t *testing.T) {
	for _, span := range []time.Duration{time.Minute, 5 * time.Hour, 7 * 24 * time.Hour, MaxRange, 10 * 365 * 24 * time.Hour} {
		step := chartStep(span)
		if step <= 0 || (span+step-1)/step > maxChartSteps {
			t.Errorf("span %v: step %v", span, step)
		}
	}
}
