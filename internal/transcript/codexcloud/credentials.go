// Package codexcloud imports Codex cloud threads.
//
// Cloud threads run on OpenAI's infrastructure, so no rollout exists on disk.
// This package reads them through the same service `codex --cloud` uses,
// writes each one as a rollout-shaped JSONL file in a Firekeeper-owned cache
// directory (never in ~/.codex), and reads those files back with the Codex
// parser. From there they take the normal redact, batch and ingest path.
//
// The service is undocumented and may change without notice; see NOTES.md. It
// is reached only by `firekeeper backfill --codex-cloud` and by the daemon
// when the user turns on `[codex_cloud] enabled = true`. It authenticates with
// the ChatGPT login `codex login` saved. The token is held in memory for one
// pass, sent only to the service's host, and never logged, cached, written,
// refreshed, or uploaded.
package codexcloud

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/firekeeper-ai/firekeeper/internal/providerdir"
	"github.com/firekeeper-ai/firekeeper/internal/transcript"
	"github.com/firekeeper-ai/firekeeper/internal/transcript/cloudsync"
)

// Credentials authenticate requests as the user signed in to Codex. Both
// values are unexported so nothing outside this package can copy or serialize
// them, and String, GoString and %v print only a placeholder.
type Credentials struct {
	token, account string
}

func (Credentials) String() string   { return "codexcloud.Credentials{redacted}" }
func (Credentials) GoString() string { return "codexcloud.Credentials{redacted}" }

// Credential errors. They carry no path contents or token.
var (
	// ErrNoLogin means there is no login file. Codex can also keep its login
	// in the system keyring, which this package does not read.
	ErrNoLogin = errors.New("codexcloud: no Codex login file found; sign in with `codex login` first (a login kept in the system keyring cannot be read)")
	// ErrNotChatGPT means Codex uses an API key, which cloud threads refuse.
	ErrNotChatGPT = errors.New("codexcloud: Codex is not signed in with ChatGPT, which cloud threads need; run `codex login`")
	// ErrTokenExpired means the saved access token is past its expiry.
	// Firekeeper never refreshes it: that would rotate Codex's own login.
	ErrTokenExpired = errors.New("codexcloud: the Codex login has expired; run `codex` once to refresh it, then try again")
	// ErrUnreadableLogin means the login file exists but could not be used.
	ErrUnreadableLogin = errors.New("codexcloud: the Codex login file could not be read")
)

const (
	maxLoginBytes = 1 << 20
	// expirySkew treats a token about to expire as expired, so a pass does
	// not start with a token that dies halfway.
	expirySkew = time.Minute
)

// LoadCredentials reads the ChatGPT login from auth.json in CODEX_HOME,
// default ~/.codex. The file is read, never written, and its refresh token is
// never decoded. home is the user's home directory.
func LoadCredentials(home string) (Credentials, error) {
	return loadCredentials(providerdir.Lookup{Home: func() (string, error) { return home, nil }}, time.Now())
}

func loadCredentials(lookup providerdir.Lookup, now time.Time) (Credentials, error) {
	dir, err := lookup.Dir(transcript.ProviderCodex)
	if err != nil {
		return Credentials{}, err
	}
	data, err := cloudsync.ReadCapped(filepath.Join(dir, "auth.json"), maxLoginBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return Credentials{}, ErrNoLogin
	}
	if err != nil {
		return Credentials{}, ErrUnreadableLogin
	}
	var login struct {
		Mode   string `json:"auth_mode"`
		Tokens *struct {
			Access  string `json:"access_token"`
			Account string `json:"account_id"`
		} `json:"tokens"`
	}
	if json.Unmarshal(data, &login) != nil {
		return Credentials{}, ErrUnreadableLogin
	}
	// Older files have no auth_mode; then the tokens decide.
	if login.Mode != "" && login.Mode != "chatgpt" || login.Tokens == nil || login.Tokens.Access == "" {
		return Credentials{}, ErrNotChatGPT
	}
	if !headerSafe(login.Tokens.Access) || !headerSafe(login.Tokens.Account) {
		return Credentials{}, ErrUnreadableLogin
	}
	if exp := tokenExpiry(login.Tokens.Access); !exp.IsZero() && !now.Add(expirySkew).Before(exp) {
		return Credentials{}, ErrTokenExpired
	}
	return Credentials{token: login.Tokens.Access, account: login.Tokens.Account}, nil
}

// headerSafe reports whether v can be sent as a header value.
func headerSafe(v string) bool {
	return v != "" && !strings.ContainsFunc(v, func(r rune) bool { return r <= ' ' || r > '~' })
}

// tokenExpiry reads the exp claim of a JWT. It is zero when the token has
// none or another shape; the service then decides.
func tokenExpiry(token string) time.Time {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if json.Unmarshal(body, &claims) != nil || claims.Exp <= 0 {
		return time.Time{}
	}
	return time.Unix(claims.Exp, 0)
}
