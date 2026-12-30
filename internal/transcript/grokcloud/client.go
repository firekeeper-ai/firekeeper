// Package grokcloud imports Grok Build cloud agents, formerly Cursor's.
//
// Cloud agents run on xAI's servers, so no transcript exists on disk. This
// package reads them through the documented Cloud Agents API, writes each one
// as a log of the Grok Build 1.x shape in a Firekeeper-owned cache directory,
// and reads those files back with the Grok parser. From there they take the
// normal redact, batch and ingest path. NOTES.md describes the API and what it
// leaves out.
//
// The API is reached only by `firekeeper backfill --grok-cloud` and by the
// daemon when the user turns on `[grok_cloud] enabled = true`. It needs an API
// key the user made for this. The key is sent only to the API's host, and
// never logged, cached, or uploaded.
package grokcloud

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultBaseURL is the Cloud Agents API, still on Cursor's domain.
	DefaultBaseURL = "https://api.cursor.com"

	pageSize       = 100
	maxPages       = 200
	maxReplyBytes  = 32 << 20
	maxStreamBytes = 256 << 20
	maxStreamLine  = 32 << 20
	requestTimeout = 60 * time.Second
	streamTimeout  = 5 * time.Minute
	maxRetryAfter  = 24 * time.Hour

	// The API allows 60 stream requests a minute; stay under it.
	streamsPerMinute = 50
)

var (
	// ErrNoKey means no API key is configured.
	ErrNoKey = errors.New("grokcloud: no API key; create one of type Grok Build at grok.com/dashboard/api-keys and set api_key under [grok_cloud] in config.toml")
	// ErrModelKey means the key is for xAI's model API, the dashboard's
	// default type.
	ErrModelKey = errors.New("grokcloud: this is a Grok API key, which cannot read cloud agents; create one of type Grok Build at grok.com/dashboard/api-keys")
)

var (
	errShape = errors.New("grokcloud: unexpected reply; the API may have changed")
	// errStreamCut is a stream that ended before its last event.
	errStreamCut = errors.New("grokcloud: the run's stream was cut off")
	// errExpired means the API no longer has the run's stream.
	errExpired = errors.New("grokcloud: the run's stream has expired")
)

// callError is a refused request. It carries the status code only, never the
// server's message, which may echo request data.
type callError struct {
	status     int
	retryAfter time.Duration
}

func (e *callError) Error() string {
	switch e.status {
	case http.StatusUnauthorized:
		return "grokcloud: the API does not accept the key; it must be of type Grok Build, not Grok API, and not expired (grok.com/dashboard/api-keys). FIREKEEPER_GROK_API_KEY overrides api_key under [grok_cloud]"
	case http.StatusForbidden:
		return "grokcloud: the key may not read cloud agents; it needs the permission to run agents, and the account a plan with API access"
	case http.StatusTooManyRequests:
		return "grokcloud: the API is rate limiting requests"
	}
	return fmt.Sprintf("grokcloud: the API returned HTTP %d", e.status)
}

// transportError is a request that got no reply.
type transportError struct{ err error }

func (e *transportError) Error() string { return "grokcloud: request failed: " + e.err.Error() }
func (e *transportError) Unwrap() error { return e.err }

// AccountWide reports whether err says the key or the API is unusable right
// now, as opposed to one agent being unreadable. A pass that hits one stops
// and backs off instead of trying the next agent.
func AccountWide(err error) bool {
	var ce *callError
	if errors.As(err, &ce) {
		switch ce.status {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusConflict, http.StatusGone:
			return false
		}
		return true
	}
	var te *transportError
	return errors.As(err, &te)
}

// RateLimited reports whether err is the API asking for fewer requests.
func RateLimited(err error) bool {
	var ce *callError
	return errors.As(err, &ce) && ce.status == http.StatusTooManyRequests
}

// RetryAfter returns the server's Retry-After hint carried by err, or zero.
func RetryAfter(err error) time.Duration {
	var ce *callError
	if errors.As(err, &ce) {
		return ce.retryAfter
	}
	return 0
}

// Client reads cloud agents with the user's API key. It has no method that
// changes anything.
type Client struct {
	// BaseURL replaces DefaultBaseURL in tests.
	BaseURL string
	// HTTP replaces the default client in tests.
	HTTP *http.Client

	// A closure keeps the key out of fmt's reflection on nested clients.
	key func() string
	// opened holds when the last streams were opened.
	opened []time.Time
	// expired is the end of the newest run whose stream was gone. The
	// streams of runs that ended before it are gone too.
	expired time.Time
}

func (*Client) String() string   { return "grokcloud.Client{redacted}" }
func (*Client) GoString() string { return "grokcloud.Client{redacted}" }

// NewClient returns a client for an API key.
func NewClient(key string) (*Client, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, ErrNoKey
	}
	if strings.HasPrefix(key, "xai-") {
		return nil, ErrModelKey
	}
	if strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return nil, errors.New("grokcloud: the API key contains characters a key never has")
	}
	return &Client{key: func() string { return key }}, nil
}

// get sends one GET. The caller closes the body. It never follows redirects,
// so the key cannot be sent anywhere but the API's host.
func (c *Client) get(ctx context.Context, path string, query url.Values, accept string) (*http.Response, error) {
	if c.key == nil {
		return nil, ErrNoKey
	}
	base := DefaultBaseURL
	if c.BaseURL != "" {
		base = strings.TrimRight(c.BaseURL, "/")
	}
	target := base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, errors.New("grokcloud: build request")
	}
	req.Header.Set("Authorization", "Bearer "+c.key())
	req.Header.Set("Accept", accept)
	client := http.Client{}
	if c.HTTP != nil {
		client = *c.HTTP
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, transportFailure(err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, &callError{status: resp.StatusCode, retryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	}
	return resp, nil
}

// transportFailure drops the URL net/http puts in its errors.
func transportFailure(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return &transportError{err}
}

func parseRetryAfter(v string) time.Duration {
	if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
		return time.Duration(min(max(n, 0), int64(maxRetryAfter/time.Second))) * time.Second
	}
	if at, err := http.ParseTime(v); err == nil {
		return min(max(time.Until(at), 0), maxRetryAfter)
	}
	return 0
}

func (c *Client) getJSON(ctx context.Context, path string, query url.Values, into any) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	resp, err := c.get(ctx, path, query, "application/json")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxReplyBytes+1))
	if err != nil {
		return transportFailure(err)
	}
	if len(data) > maxReplyBytes || json.Unmarshal(data, into) != nil {
		return errShape
	}
	return nil
}

// apiAgent is an agent as the API returns it. Lists leave out Repos.
type apiAgent struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	Repos     []struct {
		URL string `json:"url"`
	} `json:"repos"`
}

// apiRun is one prompt and the agent's work on it.
type apiRun struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	Result    string    `json:"result"`
	Git       struct {
		Branches []struct {
			RepoURL string `json:"repoUrl"`
			Branch  string `json:"branch"`
		} `json:"branches"`
	} `json:"git"`
}

// ended reports whether the run is over. A status this package does not know
// counts as still running, so nothing is imported too early.
func (r apiRun) ended() bool {
	switch r.Status {
	case "FINISHED", "ERROR", "CANCELLED", "EXPIRED":
		return true
	}
	return false
}

// apiTokens counts one run. Unlike in Grok's own files, no token is in two of
// the counts.
type apiTokens struct {
	Input      int64 `json:"inputTokens"`
	Output     int64 `json:"outputTokens"`
	CacheRead  int64 `json:"cacheReadTokens"`
	CacheWrite int64 `json:"cacheWriteTokens"`
}

// pages calls add with each page of a list until it returns false.
func pages[T any](ctx context.Context, c *Client, path string, add func([]T) bool) error {
	cursor := ""
	for range maxPages {
		var page struct {
			Items *[]T   `json:"items"`
			Next  string `json:"nextCursor"`
		}
		query := url.Values{"limit": {strconv.Itoa(pageSize)}}
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		if err := c.getJSON(ctx, path, query, &page); err != nil {
			return err
		}
		if page.Items == nil || page.Next != "" && page.Next == cursor {
			return errShape
		}
		if !add(*page.Items) || page.Next == "" {
			return nil
		}
		cursor = page.Next
	}
	return errors.New("grokcloud: the list has too many pages")
}

// agents lists the key owner's agents, archived ones included. The list is
// sorted by creation and an old agent can get a new prompt, so all of it is
// read.
func (c *Client) agents(ctx context.Context) ([]apiAgent, error) {
	var out []apiAgent
	err := pages(ctx, c, "/v1/agents", func(items []apiAgent) bool {
		out = append(out, items...)
		return true
	})
	return out, err
}

func (c *Client) agent(ctx context.Context, id string) (apiAgent, error) {
	var a apiAgent
	if err := c.getJSON(ctx, agentPath(id), nil, &a); err != nil {
		return a, err
	}
	if a.ID != id {
		return a, errShape
	}
	return a, nil
}

// runs lists an agent's runs, oldest first, that come after the ones known
// already holds.
func (c *Client) runs(ctx context.Context, id string, known map[string]bool) ([]apiRun, error) {
	var out []apiRun
	err := pages(ctx, c, agentPath(id)+"/runs", func(items []apiRun) bool {
		for _, r := range items {
			if known[r.ID] {
				return false
			}
			out = append(out, r)
		}
		return true
	})
	slices.Reverse(out)
	return out, err
}

func (c *Client) run(ctx context.Context, agent, id string) (apiRun, error) {
	var r apiRun
	if err := c.getJSON(ctx, agentPath(agent)+"/runs/"+url.PathEscape(id), nil, &r); err != nil {
		return r, err
	}
	if r.ID != id {
		return r, errShape
	}
	return r, nil
}

// runUsage is one run's tokens from the usage endpoint. The API reports zeros
// until usage is recorded; UsageUUID is omitted until then.
type runUsage struct {
	tokens   apiTokens
	recorded bool
}

// usage returns the agent's tokens by run id.
func (c *Client) usage(ctx context.Context, id string) (map[string]runUsage, error) {
	var reply struct {
		Runs *[]struct {
			ID        string    `json:"id"`
			UsageUUID string    `json:"usageUuid"`
			Usage     apiTokens `json:"usage"`
		} `json:"runs"`
	}
	if err := c.getJSON(ctx, agentPath(id)+"/usage", nil, &reply); err != nil {
		return nil, err
	}
	if reply.Runs == nil {
		return nil, errShape
	}
	out := make(map[string]runUsage, len(*reply.Runs))
	for _, r := range *reply.Runs {
		if r.ID == "" {
			continue
		}
		out[r.ID] = runUsage{
			tokens:   r.Usage,
			recorded: r.UsageUUID != "" || r.Usage != (apiTokens{}),
		}
	}
	return out, nil
}

func agentPath(id string) string { return "/v1/agents/" + url.PathEscape(id) }

// frame is one server-sent event.
type frame struct {
	id, event string
	data      []byte
}

// stream replays an ended run and calls handle with each event. It returns
// errExpired when the API no longer has the events. Any other error means the
// replay is incomplete.
func (c *Client) stream(ctx context.Context, agent string, run apiRun, handle func(frame)) error {
	if !c.expired.IsZero() && !run.UpdatedAt.After(c.expired) {
		return errExpired
	}
	if err := c.pace(ctx); err != nil {
		return err
	}
	outer := ctx
	ctx, cancel := context.WithTimeout(ctx, streamTimeout)
	defer cancel()
	resp, err := c.get(ctx, agentPath(agent)+"/runs/"+url.PathEscape(run.ID)+"/stream", nil, "text/event-stream")
	var ce *callError
	if errors.As(err, &ce) && ce.status == http.StatusGone {
		c.sawExpired(run)
		return errExpired
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	lines := bufio.NewScanner(io.LimitReader(resp.Body, maxStreamBytes))
	lines.Buffer(make([]byte, 64<<10), maxStreamLine)
	var f frame
	for lines.Scan() {
		line := lines.Text()
		if line != "" {
			field, value, _ := strings.Cut(line, ":")
			value = strings.TrimPrefix(value, " ")
			switch field {
			case "id":
				f.id = value
			case "event":
				f.event = value
			case "data":
				if f.data != nil {
					f.data = append(f.data, '\n')
				}
				f.data = append(f.data, value...)
			}
			continue
		}
		switch f.event {
		case "result", "done":
			return nil
		case "error":
			var e struct {
				Code string `json:"code"`
			}
			_ = json.Unmarshal(f.data, &e)
			if e.Code == "stream_expired" {
				c.sawExpired(run)
				return errExpired
			}
			if run.Status == "ERROR" {
				return nil // the run's own failure, not the stream's
			}
			return errStreamCut
		}
		if f.data != nil {
			handle(f)
		}
		f = frame{}
	}
	if outer.Err() != nil {
		return outer.Err()
	}
	return errStreamCut
}

func (c *Client) sawExpired(run apiRun) {
	if run.UpdatedAt.After(c.expired) {
		c.expired = run.UpdatedAt
	}
}

// pace waits until another stream may be opened.
func (c *Client) pace(ctx context.Context) error {
	if len(c.opened) >= streamsPerMinute {
		if wait := time.Until(c.opened[0].Add(time.Minute)); wait > 0 {
			timer := time.NewTimer(wait)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
			}
		}
		c.opened = c.opened[1:]
	}
	c.opened = append(c.opened, time.Now())
	return nil
}
