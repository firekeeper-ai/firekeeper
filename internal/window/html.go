package window

import (
	"fmt"
	"html/template"
	"io"
	"time"
)

// WriteHTML renders the report as one self-contained page: no scripts, no
// external requests. Working directories are left out; only project names show.
func WriteHTML(w io.Writer, r Report) error {
	return page.Execute(w, r)
}

var page = template.Must(template.New("window").Funcs(template.FuncMap{
	"n":          count,
	"time":       func(t interface{ Format(string) string }) string { return t.Format("Jan 2 15:04 MST") },
	"pct":        pct,
	"perTurn":    func(total int64, turns int) int64 { return total / int64(turns) },
	"share":      shareOf,
	"buckets":    chartCols,
	"groupsOf":   groupRows,
	"bar":        barWidth,
	"deref":      func(f *float64) float64 { return *f },
	"cumulative": cumulativeChart,
}).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Provider}} {{.Name}}</title>
<style>
:root{--bg:#fafafa;--raised:#f4f4f5;--fg:#171717;--fg2:#525252;--mute:#737373;--line:rgba(23,23,23,.08);--fill:rgba(23,23,23,.28);--accent:#c2500f;--s1:#2a78d6;--s2:#eb6834;--s3:#1baf7a;--so:#a3a3a3;--ease:cubic-bezier(.22,1,.36,1)}
@media (prefers-color-scheme:dark){:root{--bg:#141415;--raised:#232325;--fg:#ededed;--fg2:#a1a1a6;--mute:#85858b;--line:rgba(237,237,237,.08);--fill:rgba(237,237,237,.3);--accent:#f08a4b;--s1:#3987e5;--s2:#d95926;--s3:#199e70;--so:#6b6b70}}
*{box-sizing:border-box}
body{margin:0;padding:48px 16px 64px;background:var(--bg);color:var(--fg);font:15px/22px system-ui,-apple-system,"Segoe UI",sans-serif;-webkit-font-smoothing:antialiased}
main{max-width:960px;margin:0 auto}
h1{font-size:28px;line-height:32px;font-weight:500;margin:0 0 8px}
h2{font-size:15px;line-height:20px;font-weight:500;margin:48px 0 12px}
.mute{color:var(--mute)}.sub{color:var(--fg2);margin:0}.note{color:var(--mute);font-size:13px;line-height:20px;margin:8px 0 0}
.mono,td.r,th.r,.stats dd,.col .v,.col .l{font-family:ui-monospace,"SF Mono",Menlo,Consolas,monospace;font-variant-numeric:tabular-nums}
.stats{display:flex;flex-wrap:wrap;align-items:flex-end;gap:24px 48px;margin:32px 0 0}.stats .big{flex-basis:100%}.stats div{min-width:96px}
.stats dt{color:var(--mute);font-size:13px;line-height:20px}.stats dd{margin:4px 0 0;font-size:20px;line-height:24px}.stats .big dd{font-size:32px;line-height:32px}
table{width:100%;border-collapse:collapse;font-variant-numeric:tabular-nums}
th,td{text-align:left;padding:8px 12px;border-bottom:1px solid var(--line);vertical-align:middle}
th{font-weight:400;color:var(--mute);font-size:13px;line-height:20px}
td.r,th.r{text-align:right;font-size:14px}
.bar{height:4px;background:var(--fill);border-radius:2px;min-width:1px}
.wrap{overflow-x:auto}
.chart{display:flex;gap:8px;align-items:stretch;height:200px}.chart.dense{gap:2px}.chart.dense .v,.chart.dense .l{display:none}.ends{display:flex;justify-content:space-between;margin-top:4px;font-family:ui-monospace,"SF Mono",Menlo,Consolas,monospace;font-size:12px;line-height:16px;color:var(--mute)}
.col{flex:1;min-width:0;display:flex;flex-direction:column;justify-content:flex-end;gap:4px;text-align:center}
.col .cb{flex:1;display:flex;align-items:flex-end;background:var(--raised);border-radius:6px;overflow:hidden}
.col .cb i{display:block;width:100%;background:var(--fill);border-radius:4px 4px 0 0;min-height:1px}
.col.top .cb i{background:var(--accent)}
.col .v{font-size:12px;line-height:16px;color:var(--fg2)}.col .l{font-size:12px;line-height:16px;color:var(--mute)}
tr.det{display:none}tr:has(.tg:checked)+tr.det{display:table-row}
tr.det>td{background:var(--raised);padding:16px 20px}
.tg{position:absolute;opacity:0}
label.s{cursor:pointer;transition:color 150ms var(--ease)}label.s:hover{color:var(--fg2)}
label.s:before{content:"\25B8";display:inline-block;width:16px;color:var(--mute)}
.tg:checked+label.s:before{content:"\25BE"}.tg:focus-visible+label.s{outline:2px solid var(--accent);outline-offset:2px;border-radius:4px}
.det h3{font-size:13px;line-height:20px;color:var(--mute);margin:0 0 8px;font-weight:400}
.cols{display:flex;gap:32px;flex-wrap:wrap}.cols>div{flex:1 1 260px}
.det table td,.det table th{padding:4px 8px}.det p{margin:8px 0 0;font-size:13px;line-height:20px}
.cum{position:relative;margin-top:8px}.cum svg{display:block;width:100%;height:240px}
.cum .fut{fill:var(--raised)}.cum .grid{stroke:var(--line);stroke-width:1}
.cum path.l{stroke:var(--bg);stroke-width:1.5;stroke-linejoin:round}
.cum .s1{fill:var(--s1)}.cum .s2{fill:var(--s2)}.cum .s3{fill:var(--s3)}.cum .so{fill:var(--so)}
.cum .now{stroke:var(--fg2);stroke-width:1.5}.cum .pace{fill:none;stroke:var(--fg2);stroke-width:2;stroke-dasharray:6 5}
.cum rect.hit{fill:transparent}.cum rect.hit:hover{fill:var(--line)}
.cum svg *{vector-effect:non-scaling-stroke}
.cum .ax{position:relative;height:20px;margin-top:6px}.cum .ax span{position:absolute;top:0;font-size:12px;line-height:16px;color:var(--mute);white-space:nowrap;padding-left:4px}
.cum .nw{position:absolute;top:0;font-size:12px;line-height:16px;color:var(--fg2);transform:translateX(-100%);padding-right:6px}
.cum .lv{position:absolute;left:4px;transform:translateY(-100%);font-size:12px;line-height:16px;color:var(--mute);pointer-events:none}
.lg{display:flex;flex-wrap:wrap;gap:8px 24px;margin:20px 0 0;padding:0;list-style:none;font-size:13px;line-height:20px;color:var(--fg2)}
.lg .s1{background:var(--s1)}.lg .s2{background:var(--s2)}.lg .s3{background:var(--s3)}.lg .so{background:var(--so)}
.lg i{display:inline-block;width:10px;height:10px;border-radius:2px;margin-right:8px}.lg .dash{width:16px;height:0;border-top:2px dashed var(--fg2);border-radius:0;vertical-align:middle}
footer{margin-top:64px;color:var(--mute);font-size:13px;line-height:20px;max-width:640px}
@media (max-width:560px){.chart{height:160px}}
</style></head><body><main>
<h1>{{.Provider}}, {{.Name}}</h1>
<p class="sub">{{time .Start}} to {{time .End}}{{if eq .Basis "range"}} (a chosen range, not a quota window){{else if eq .Basis "rolling"}} (rolling, no reset time known){{else if .Previous}} (counted back from the provider's reset){{else}} (ends at the provider's reset){{end}}</p>
{{range .Notes}}<p class="note">{{.}}</p>{{end}}
<dl class="stats">
<div class="big"><dt>Tokens</dt><dd>{{n .Total.Total}}</dd></div>
{{if .UsedPercent}}<div><dt>Reported used</dt><dd>{{pct (deref .UsedPercent)}}</dd></div>{{end}}
{{with .Pace}}<div><dt>Pace at reset</dt><dd>{{n .Tokens}}{{if .UsedPercent}} · {{pct (deref .UsedPercent)}}{{end}}</dd></div>{{end}}
<div><dt>Input</dt><dd>{{n .Total.Input}}</dd></div>
<div><dt>Output</dt><dd>{{n .Total.Output}}</dd></div>
<div><dt>Cache</dt><dd>{{n .Total.Cache}}</dd></div>
<div><dt>Sessions</dt><dd>{{len .Sessions}}</dd></div>
</dl>
{{template "cumulative" (cumulative .)}}
{{if .Hourly}}<h2>By hour</h2>{{template "chart" (buckets .Hourly "15:04" .Total.Total)}}{{end}}
{{if .Daily}}<h2>By day</h2>{{template "chart" (buckets .Daily "Mon 2" .Total.Total)}}{{end}}
<h2>Sessions</h2><div class="wrap"><table><tr><th>Session</th><th>Project</th><th>Active</th><th class="r">Turns</th><th class="r">Tokens</th><th class="r">Share</th><th style="width:16%"></th></tr>
{{range $i, $s := .Sessions}}<tr><td><input type="checkbox" class="tg" id="s{{$i}}"><label class="s" for="s{{$i}}">{{.Title}}</label></td><td>{{.Project}}</td><td class="mute">{{time .FirstAt}} to {{.LastAt.Format "15:04"}}</td><td class="r">{{.Turns}}</td><td class="r">{{n .Tokens.Total}}</td><td class="r">{{pct .SharePct}}</td><td><div class="bar" style="{{bar .Tokens.Total $.Total.Total}}"></div></td></tr>
<tr class="det"><td colspan="7"><div class="cols">
<div><h3>Tokens</h3><table><tr><td>Input</td><td class="r">{{n .Tokens.Input}}</td><td class="r">{{share .Tokens.Input .Tokens.Total}}</td></tr><tr><td>Output</td><td class="r">{{n .Tokens.Output}}</td><td class="r">{{share .Tokens.Output .Tokens.Total}}</td></tr><tr><td>Cache</td><td class="r">{{n .Tokens.Cache}}</td><td class="r">{{share .Tokens.Cache .Tokens.Total}}</td></tr></table>
<p class="mute">{{.Turns}} turns, {{.ToolCalls}} tool calls{{if .Turns}}, {{n (perTurn .Tokens.Total .Turns)}} tokens/turn{{end}}</p></div>
<div><h3>Models</h3><table>{{range .ByModel}}<tr><td>{{.Name}}</td><td class="r">{{n .Tokens.Total}}</td><td class="r">{{share .Tokens.Total $s.Tokens.Total}}</td></tr>{{else}}<tr><td class="mute">None</td></tr>{{end}}</table></div>
<div><h3>Activity</h3><table>{{range .Activity}}<tr><td>{{time .Start}}</td><td class="r">{{n .Tokens.Total}}</td><td style="width:40%"><div class="bar" style="{{bar .Tokens.Total $s.Tokens.Total}}"></div></td></tr>{{else}}<tr><td class="mute">None</td></tr>{{end}}</table></div>
</div></td></tr>
{{else}}<tr><td colspan="7" class="mute">No activity in this window</td></tr>{{end}}</table></div>
<h2>By model</h2>{{template "groups" (groupsOf .ByModel .Total.Total)}}
<h2>By project</h2>{{template "groups" (groupsOf .ByProject .Total.Total)}}
<footer>Local transcripts only. Token totals can be incomplete and are not the provider's billing figure. Generated {{time .GeneratedAt}}.</footer>
</main></body></html>`))

func init() {
	template.Must(page.Parse(`{{define "chart"}}<div class="chart{{if .Dense}} dense{{end}}">{{range .Cols}}<div class="col{{if .Top}} top{{end}}" title="{{.Label}}: {{n .Tokens}} tokens, {{.Share}}"><span class="v">{{n .Tokens}}<br>{{.Share}}</span><div class="cb"><i style="{{.Height}}"></i></div><span class="l">{{.Label}}</span></div>{{end}}</div>{{if .Dense}}<div class="ends"><span>{{.First}}</span><span>{{.Last}}</span></div>{{end}}{{end}}
{{define "cumulative"}}{{if .Layers}}<h2>Running total</h2><div class="cum"><svg viewBox="0 0 1000 240" preserveAspectRatio="none" role="img" aria-label="Running token total by model, from the start to the end">
{{if .FutureW}}<rect class="fut" x="{{.NowX}}" y="0" width="{{.FutureW}}" height="240"/>{{end}}
{{range .Ticks}}<line class="grid" x1="{{.X}}" x2="{{.X}}" y1="0" y2="240"/>{{end}}{{range .Levels}}<line class="grid" x1="0" x2="1000" y1="{{.Y}}" y2="{{.Y}}"/>{{end}}<line class="grid" x1="0" x2="1000" y1="239.5" y2="239.5"/>
{{range .Layers}}<path class="l {{.Class}}" d="{{.Path}}"/>{{end}}
{{if .PacePath}}<path class="pace" d="{{.PacePath}}"/>{{end}}
{{if .NowX}}<line class="now" x1="{{.NowX}}" x2="{{.NowX}}" y1="0" y2="240"/>{{end}}
{{range .Hits}}<rect class="hit" x="{{.X}}" y="0" width="{{.W}}" height="240"><title>{{.Title}}</title></rect>{{end}}
</svg>{{range .Levels}}<span class="lv" style="{{.Top}}">{{.Label}}</span>{{end}}
<div class="ax">{{range .Ticks}}<span style="{{.Left}}">{{.Label}}</span>{{end}}</div>{{if .NowX}}<span class="nw" style="{{.NowLeft}}">now</span>{{end}}</div>
<ul class="lg">{{range .Layers}}<li><i class="{{.Class}}"></i>{{.Name}} · {{n .Tokens}}</li>{{end}}{{if .PacePath}}<li><i class="dash"></i>at this pace: {{n .Pace.Tokens}} by reset</li>{{end}}</ul>{{end}}{{end}}
{{define "groups"}}<table>{{range .}}<tr><td>{{.Name}}</td><td class="r">{{n .Tokens}}</td><td class="r">{{.Share}}</td><td style="width:30%"><div class="bar" style="{{.Bar}}"></div></td></tr>{{else}}<tr><td class="mute">None</td></tr>{{end}}</table>{{end}}`))
}

type chartCol struct {
	Label  string
	Tokens int64
	Share  string
	Height template.CSS
	Top    bool // the busiest bucket carries the accent
}

// barChart is the per-hour or per-day bars. Dense charts have too many
// columns to label each, so they label only the ends.
type barChart struct {
	Cols        []chartCol
	Dense       bool
	First, Last string
}

// maxLabelledBars is how many bars still fit a label each.
const maxLabelledBars = 14

// chartCols turns buckets into columns scaled to the busiest one.
func chartCols(bs []Bucket, layout string, total int64) barChart {
	var peak int64
	for _, b := range bs {
		peak = max(peak, b.Tokens.Total)
	}
	cols := make([]chartCol, len(bs))
	for i, b := range bs {
		cols[i] = chartCol{Label: b.Start.Format(layout), Tokens: b.Tokens.Total, Share: shareOf(b.Tokens.Total, total), Height: "height:0", Top: peak > 0 && b.Tokens.Total == peak}
		if peak > 0 {
			cols[i].Height = template.CSS(fmt.Sprintf("height:%.1f%%", float64(b.Tokens.Total)/float64(peak)*100))
		}
	}
	chart := barChart{Cols: cols, Dense: len(cols) > maxLabelledBars}
	if len(cols) > 0 {
		chart.First, chart.Last = cols[0].Label, cols[len(cols)-1].Label
	}
	return chart
}

type groupRow struct {
	Name   string
	Tokens int64
	Share  string
	Bar    template.CSS
}

func groupRows(gs []Group, total int64) []groupRow {
	rows := make([]groupRow, len(gs))
	for i, g := range gs {
		rows[i] = groupRow{g.Name, g.Tokens.Total, shareOf(g.Tokens.Total, total), barWidth(g.Tokens.Total, total)}
	}
	return rows
}

func shareOf(part, total int64) string {
	if total <= 0 {
		return pct(0)
	}
	return pct(float64(part) / float64(total) * 100)
}

func barWidth(part, total int64) template.CSS {
	if total <= 0 {
		return "width:0"
	}
	return template.CSS(fmt.Sprintf("width:%.1f%%", float64(part)/float64(total)*100))
}

func pct(f float64) string { return fmt.Sprintf("%.1f%%", f) }

func count(n int64) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// Name says what the report covers: "weekly window", "previous weekly
// window", "3 back 5-hour window", or "usage range".
func (r Report) Name() string {
	switch {
	case r.Basis == BasisRange:
		return "usage range"
	case r.Previous == 1:
		return "previous " + r.Period.Label() + " window"
	case r.Previous > 1:
		return fmt.Sprintf("%d back %s window", r.Previous, r.Period.Label())
	default:
		return r.Period.Label() + " window"
	}
}

// WriteText prints a short table of the busiest sessions.
func WriteText(w io.Writer, r Report) {
	end := "15:04 MST"
	if r.Daily != nil || r.End.Sub(r.Start) > 12*time.Hour {
		end = "Jan 2 15:04 MST"
	}
	fmt.Fprintf(w, "%s %s %s to %s\n", r.Provider, r.Name(), r.Start.Local().Format("Jan 2 15:04"), r.End.Local().Format(end))
	if r.UsedPercent != nil {
		fmt.Fprintf(w, "provider reports %.0f%% used\n", *r.UsedPercent)
	}
	if p := r.Pace(); p != nil {
		fmt.Fprintf(w, "at this pace: %s tokens by the window end", count(p.Tokens))
		if p.UsedPercent != nil {
			fmt.Fprintf(w, " (about %.0f%% used)", *p.UsedPercent)
		}
		fmt.Fprintln(w)
	}
	fmt.Fprintf(w, "%s tokens (%s in, %s out, %s cache) across %d sessions\n\n",
		count(r.Total.Total), count(r.Total.Input), count(r.Total.Output), count(r.Total.Cache), len(r.Sessions))
	for _, s := range r.Sessions {
		fmt.Fprintf(w, "%6.1f%%  %12s  %-16.16s  %s\n", s.SharePct, count(s.Tokens.Total), s.Project, s.Title)
	}
	for _, note := range r.Notes {
		fmt.Fprintf(w, "\nnote: %s\n", note)
	}
}
