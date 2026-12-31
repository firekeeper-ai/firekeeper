package daemon

import (
	"context"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/parallel"
	"github.com/firekeeper-ai/firekeeper/internal/reporter"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
)

// usageLimitsInterval is the time between reads of the providers' usage
// limits. A read starts a Codex app-server and calls Anthropic and GitHub, so
// it is much slower than the upload interval.
const usageLimitsInterval = 10 * time.Minute

// UsageLimitSource reads one provider's usage limits. ok is false, with no
// error, for a provider that has none to report: it publishes no quota, is not
// signed in, or its lookup is turned off. An error must be safe to log.
type UsageLimitSource func(ctx context.Context, p transcript.Provider) (limit reporter.UsageLimit, ok bool, err error)

type limitReading struct {
	limit reporter.UsageLimit
	ok    bool
	err   error
}

// limitsPoller reads usage limits in the background, so a slow provider never
// holds up an upload pass. Only the goroutine that calls poll and sent uses
// its fields; a read hands its result over through results.
type limitsPoller struct {
	read      UsageLimitSource
	providers []transcript.Provider
	logf      func(string, ...any)
	now       func() time.Time

	results chan []limitReading
	running bool
	next    time.Time
	// unsent is the last read, kept until a heartbeat has carried it.
	unsent []reporter.UsageLimit
	// problems is the last logged error of each provider, so a lasting one
	// is logged once.
	problems map[transcript.Provider]string
}

func newLimitsPoller(read UsageLimitSource, providers []transcript.Provider, logf func(string, ...any), now func() time.Time) *limitsPoller {
	return &limitsPoller{read: read, providers: providers, logf: logf, now: now,
		results: make(chan []limitReading, 1), problems: map[transcript.Provider]string{}}
}

// poll takes the result of a finished read, starts another when one is due,
// and returns the limits the next heartbeat should carry. It never waits.
func (l *limitsPoller) poll(ctx context.Context) []reporter.UsageLimit {
	select {
	case readings := <-l.results:
		l.running = false
		l.take(readings)
	default:
	}
	if now := l.now(); !l.running && !now.Before(l.next) {
		l.running, l.next = true, now.Add(usageLimitsInterval)
		go func() {
			readings := make([]limitReading, len(l.providers))
			parallel.Each(len(l.providers), func(i int) {
				r := &readings[i]
				r.limit, r.ok, r.err = l.read(ctx, l.providers[i])
			})
			l.results <- readings
		}()
	}
	return l.unsent
}

// sent records that a heartbeat delivered what poll returned.
func (l *limitsPoller) sent() { l.unsent = nil }

func (l *limitsPoller) take(readings []limitReading) {
	var limits []reporter.UsageLimit
	for i, r := range readings {
		p, problem := l.providers[i], ""
		if r.err != nil {
			problem = r.err.Error()
		} else if r.ok {
			limits = append(limits, r.limit)
		}
		if problem != "" && problem != l.problems[p] {
			l.logf("usage limits: %s: %s", p, problem)
		}
		l.problems[p] = problem
	}
	if len(limits) > 0 {
		l.unsent = limits
	}
}
