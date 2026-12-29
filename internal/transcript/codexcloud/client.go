package codexcloud

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protowire"

	"github.com/firekeeper-ai/firekeeper/internal/session"
)

const (
	// DefaultBaseURL is the service `codex --cloud` talks to.
	DefaultBaseURL = "https://codex-cloud-backend.chatgpt.com"

	servicePath = "/oaiproto.codex_app_server_backend.ThreadService/"

	pageSize       = 100
	maxPages       = 1000
	maxPagedBytes  = 128 << 20
	maxReplyBytes  = 64 << 20
	maxCursorSize  = 4096
	requestTimeout = 90 * time.Second
	maxRetryAfter  = 24 * time.Hour
)

// gRPC status codes this package treats specially.
const (
	codeInvalidArgument  = 3
	codeNotFound         = 5
	codePermissionDenied = 7
	codeRateLimited      = 8
	codeUnauthenticated  = 16
)

// cloudOriginators are the clients whose threads are Codex cloud runs, the same
// list the Codex CLI shows under --cloud. The service also holds threads of
// other ChatGPT products, which are not Firekeeper's to upload.
var cloudOriginators = []string{"codex_cloud", "codex_work_cca"}

var errShape = errors.New("codexcloud: unexpected reply; the internal service may have changed")

// callError is a refused or failed call. It carries status codes only, never
// the server's message, which may echo request data.
type callError struct {
	http, grpc int
	retryAfter time.Duration
}

func (e *callError) Error() string {
	switch {
	case e.http == http.StatusUnauthorized, e.http == http.StatusForbidden, e.grpc == codeUnauthenticated:
		return "codexcloud: the service refused the Codex login; sign in again with `codex login`"
	case e.http == http.StatusTooManyRequests, e.grpc == codeRateLimited:
		return "codexcloud: the service is rate limiting requests"
	case e.http != http.StatusOK:
		return fmt.Sprintf("codexcloud: the service returned HTTP %d", e.http)
	}
	return fmt.Sprintf("codexcloud: the service returned gRPC status %d", e.grpc)
}

// transportError is a request that got no complete reply.
type transportError struct{ err error }

func (e *transportError) Error() string { return "codexcloud: request failed: " + e.err.Error() }
func (e *transportError) Unwrap() error { return e.err }

// AccountWide reports whether err says the login or the service is unusable
// right now, as opposed to one thread being unreadable. A pass that hits one
// stops and backs off instead of trying the next thread.
func AccountWide(err error) bool {
	var ce *callError
	if errors.As(err, &ce) {
		if ce.http != http.StatusOK {
			return true
		}
		switch ce.grpc {
		case codeInvalidArgument, codeNotFound, codePermissionDenied:
			return false
		}
		return true
	}
	var te *transportError
	return errors.As(err, &te)
}

// RetryAfter returns the server's Retry-After hint carried by err, or zero.
func RetryAfter(err error) time.Duration {
	var ce *callError
	if errors.As(err, &ce) {
		return ce.retryAfter
	}
	return 0
}

// Client reads cloud threads with a user's Codex login. It has no method that
// changes anything.
type Client struct {
	// BaseURL replaces DefaultBaseURL in tests.
	BaseURL string
	// HTTP replaces the default client in tests.
	HTTP *http.Client

	// A closure keeps credentials out of fmt's reflection on nested clients.
	auth func() (token, account string)
}

func (Client) String() string   { return "codexcloud.Client{redacted}" }
func (Client) GoString() string { return "codexcloud.Client{redacted}" }

// NewClient returns a client for creds. It never follows redirects, so the
// token cannot be sent anywhere but the service's host.
func NewClient(creds Credentials) *Client {
	return &Client{auth: func() (string, string) { return creds.token, creds.account }}
}

// call sends one unary gRPC request and returns the reply message.
func (c *Client) call(ctx context.Context, method string, msg []byte) (message, int, error) {
	if c.auth == nil {
		return nil, 0, errors.New("codexcloud: client has no credentials")
	}
	base := DefaultBaseURL
	if c.BaseURL != "" {
		base = strings.TrimRight(c.BaseURL, "/")
	}
	// A gRPC frame is a compression flag, a length, and the message.
	frame := binary.BigEndian.AppendUint32([]byte{0}, uint32(len(msg)))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+servicePath+method, bytes.NewReader(append(frame, msg...)))
	if err != nil {
		return nil, 0, errors.New("codexcloud: build request")
	}
	token, account := c.auth()
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("ChatGPT-Account-ID", account)
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: requestTimeout}
	}
	noRedirects := *client
	noRedirects.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := noRedirects.Do(req)
	if err != nil {
		return nil, 0, transportFailure(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return nil, 0, &callError{http: resp.StatusCode, retryAfter: retryAfter(resp.Header.Get("Retry-After"))}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReplyBytes+6))
	if err != nil {
		return nil, 0, transportFailure(ctx, err)
	}
	if len(body) > maxReplyBytes+5 {
		return nil, 0, errors.New("codexcloud: reply too large")
	}
	// The status is in the trailers, or in the headers of a reply with no body.
	status := resp.Trailer.Get("Grpc-Status")
	if status == "" {
		status = resp.Header.Get("Grpc-Status")
	}
	code, err := strconv.Atoi(status)
	if err != nil {
		return nil, 0, errShape
	}
	if code != 0 {
		return nil, 0, &callError{http: http.StatusOK, grpc: code, retryAfter: retryAfter(resp.Header.Get("Retry-After"))}
	}
	if len(body) < 5 || body[0] != 0 || uint64(binary.BigEndian.Uint32(body[1:5])) != uint64(len(body)-5) {
		return nil, 0, errShape
	}
	reply, err := decode(body[5:])
	return reply, len(body), err
}

func transportFailure(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// The URL error text can include the request URL; keep the cause only.
	var uerr *url.Error
	if errors.As(err, &uerr) {
		err = uerr.Err
	}
	return &transportError{err: err}
}

// retryAfter reads a Retry-After header in seconds; anything else is zero.
func retryAfter(v string) time.Duration {
	secs, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil || secs <= 0 {
		return 0
	}
	return time.Duration(min(secs, int64(maxRetryAfter/time.Second))) * time.Second
}

// pages walks a paged method. query returns the request without its cursor,
// which goes in field cursorField. The service may return short or empty pages
// and still have more, so only a missing cursor ends the walk, or accept
// returning false.
func (c *Client) pages(ctx context.Context, method string, query []byte, cursorField protowire.Number, accept func(message) (bool, error)) error {
	seen := map[string]bool{}
	cursor, total := "", 0
	for range maxPages {
		msg := bytes.Clone(query)
		if cursor != "" {
			msg = appendString(msg, cursorField, cursor)
		}
		reply, n, err := c.call(ctx, method, msg)
		if err != nil {
			return err
		}
		if total += n; total > maxPagedBytes {
			return errors.New("codexcloud: paged reply too large")
		}
		rows, ok, err := reply.message(1)
		if err != nil || !ok {
			return errShape
		}
		values, err := rows.messages(1)
		if err != nil {
			return errShape
		}
		for _, row := range values {
			more, err := accept(row)
			if err != nil || !more {
				return err
			}
		}
		cursor = reply.text(2)
		if cursor == "" {
			return nil
		}
		if len(cursor) > maxCursorSize || seen[cursor] {
			return errors.New("codexcloud: repeated or invalid page cursor; the internal service may have changed")
		}
		seen[cursor] = true
	}
	return errors.New("codexcloud: too many pages")
}

// Thread is the metadata the service lists for one cloud thread.
type Thread struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	CWD       string    `json:"cwd"`
	Model     string    `json:"model"`
	Branch    string    `json:"branch"`
	ParentID  string    `json:"parent_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// Active is set while a turn is running, when the last items can still
	// change.
	Active bool `json:"active"`
	// Events is how many transcript lines the cache holds; set by Sync.
	Events int `json:"events"`
	// Schema is the cache layout version; set by Sync.
	Schema int `json:"schema"`
}

// Threads lists the threads updated after the given time, newest update
// first. Archived ones are a separate list.
func (c *Client) Threads(ctx context.Context, after time.Time, archived bool) ([]Thread, error) {
	const byUpdate, descending = 2, 2
	query := appendUint(nil, 2, pageSize)
	query = appendUint(query, 3, byUpdate)
	query = appendUint(query, 4, descending)
	query = appendUint(query, 5, protowire.EncodeBool(archived))
	var originators []byte
	for _, name := range cloudOriginators {
		originators = appendString(originators, 1, name)
	}
	query = appendString(query, 6, string(originators))
	var out []Thread
	err := c.pages(ctx, "ListThreads", query, 1, func(m message) (bool, error) {
		t, keep, err := threadFrom(m)
		if err != nil {
			return false, err
		}
		if !after.IsZero() && !t.UpdatedAt.After(after) {
			return false, nil // everything later in the list is older
		}
		if keep {
			out = append(out, t)
		}
		return true, nil
	})
	return out, err
}

// threadFrom also reports whether the thread is one to import. The originator
// is checked again here in case the service ignores the filter.
func threadFrom(m message) (t Thread, keep bool, err error) {
	t = Thread{ID: m.text(14), Title: m.text(17), CWD: m.text(6), Model: m.text(15), ParentID: m.text(19)}
	updated, ok := m.uint(32)
	if !session.ValidUUID(t.ID) || !ok {
		return Thread{}, false, errShape
	}
	t.UpdatedAt = time.Unix(int64(updated), 0).UTC()
	if created, ok := m.uint(5); ok {
		t.CreatedAt = time.Unix(int64(created), 0).UTC()
	}
	if !session.ValidUUID(t.ParentID) {
		t.ParentID = ""
	}
	if git, ok, err := m.message(12); err == nil && ok {
		t.Branch = git.text(1)
	}
	if status, ok, err := m.message(29); err == nil && ok {
		_, t.Active = status[4]
	}
	ephemeral, _ := m.uint(9)
	return t, ephemeral == 0 && slices.Contains(cloudOriginators, m.text(18)), nil
}

// Items returns the whole history of a thread, oldest first.
func (c *Client) Items(ctx context.Context, threadID string) ([]item, error) {
	const ascending = 1
	query := appendString(nil, 1, threadID)
	query = appendUint(query, 4, pageSize)
	query = appendUint(query, 5, ascending)
	var out []item
	err := c.pages(ctx, "ListItems", query, 3, func(m message) (bool, error) {
		it, err := itemFrom(m)
		if err != nil {
			return false, err
		}
		out = append(out, it)
		return true, nil
	})
	return out, err
}
