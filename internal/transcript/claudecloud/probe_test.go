package claudecloud

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProbePrintsShapesNotValues(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/code/channels":
			_, _ = w.Write([]byte(`{"data":[{"id":"chan_a1","name":"private name","docs/private.md":1}]}`))
		case strings.HasSuffix(r.URL.Path, "/timeline"):
			_, _ = w.Write([]byte(`{"rows":[{"session_id":"cse_b2","input":{"private_field":1}}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"type":"not_found_error","message":"nope"}}`))
		}
	}))
	defer srv.Close()
	c := NewClient(Credentials{token: testToken, OrgUUID: testOrg})
	c.BaseURL = srv.URL + "/v1"
	var out strings.Builder
	Probe(context.Background(), c, "", &out)
	got := out.String()
	for _, want := range []string{"$.data[].id: chan_ id (1)", "$.rows[].session_id: cse_ id (1)", "## code session events", "not_found_error"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	for _, secret := range []string{"private", "chan_a1", "cse_b2", "session_b2", testToken, testOrg} {
		if strings.Contains(got, secret) {
			t.Errorf("printed %q:\n%s", secret, got)
		}
	}
}
