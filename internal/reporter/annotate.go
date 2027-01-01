package reporter

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

var (
	// ErrSessionNotUploaded means the server has no such session yet.
	ErrSessionNotUploaded = errors.New("the server does not have this session")
	// ErrNoAnnotations means the server predates labels and scores.
	ErrNoAnnotations = errors.New("this server does not support labels and scores; update it")
)

// Score is how a run went. Each part is optional.
type Score struct {
	Passed   *bool      `json:"passed"`
	Value    *float64   `json:"value"`
	Note     string     `json:"note"`
	ScoredAt *time.Time `json:"scored_at"`
}

// Annotations is what a server keeps with a session besides its transcript.
type Annotations struct {
	Labels map[string]string `json:"labels"`
	Score  *Score            `json:"score"`
	RunURL string            `json:"run_url"`
}

// AnnotationPatch is the body of PATCH /v1/sessions/{uid}/annotations. A
// field left out keeps what is stored. A nil label removes that label, and
// Score holds either a map of the parts to change or ClearScore.
type AnnotationPatch struct {
	Labels map[string]*string `json:"labels,omitempty"`
	Score  any                `json:"score,omitempty"`
	RunURL *string            `json:"run_url,omitempty"`
}

// ClearScore is the AnnotationPatch.Score that removes the whole score.
var ClearScore any = jsonNull{}

type jsonNull struct{}

func (jsonNull) MarshalJSON() ([]byte, error) { return []byte("null"), nil }

// Annotate changes one session's labels, score and tracker link, and returns
// what the server stores afterwards. An empty patch only reads. The caller
// redacts the values. Errors never contain the token.
func Annotate(ctx context.Context, server, token, machineID, sessionID string, patch AnnotationPatch, client *http.Client) (Annotations, error) {
	var out Annotations
	server, err := CleanServer(server)
	if err != nil {
		return out, err
	}
	endpoint := server + "/v1/sessions/" + url.PathEscape(machineID+":"+sessionID) + "/annotations"
	_, err = call(ctx, linkClient(client), http.MethodPatch, endpoint, token, patch, &out)
	var ae *apiError
	if errors.As(err, &ae) {
		switch {
		case ae.Status == http.StatusUnauthorized:
			return out, ErrUnauthorized
		case ae.Code == "not_found":
			return out, ErrSessionNotUploaded
		case ae.Status == http.StatusNotFound || ae.Status == http.StatusMethodNotAllowed:
			return out, ErrNoAnnotations
		case ae.Status == http.StatusForbidden:
			// A server that predates this endpoint asks for another scope.
			return out, fmt.Errorf("%w; the server may need an update to support labels and scores", err)
		}
	}
	return out, err
}

// IsLoopback reports whether server is on this machine, where a server may
// run without accounts and needs no token.
func IsLoopback(server string) bool {
	u, err := url.Parse(server)
	return err == nil && loopbackHost(u.Hostname())
}
