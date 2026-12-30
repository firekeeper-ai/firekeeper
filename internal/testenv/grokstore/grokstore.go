// Package grokstore writes synthetic Grok Build 2.x sessions for tests, in
// the layout internal/session reads: a SQLite key-value table of blobs named
// by their SHA-256.
package grokstore

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
	_ "modernc.org/sqlite" // the driver WriteDatabase opens
)

// Session is what a session folder holds. Messages, and those of Archives,
// are the JSON Grok Build writes for each.
type Session struct {
	Meta     string
	Usage    string
	Messages []string
	Turns    []Turn
	Archives []Archive
}

// Archive is one compaction: the messages it replaced and their summary.
type Archive struct {
	Messages []string
	Summary  string
}

// Turn holds the times of one prompt's work, in Unix milliseconds.
type Turn struct {
	RequestID string
	Started   int64
	Steps     []Step
}

// Step is a tool call when Call is set, and otherwise a reply.
type Step struct {
	Text    string
	Call    string
	Started int64
	Done    int64
}

type database struct{ blobs map[string][]byte }

func (d database) put(data []byte) []byte {
	sum := sha256.Sum256(data)
	d.blobs[hex.EncodeToString(sum[:])] = data
	return sum[:]
}

func bytesField(out []byte, number protowire.Number, value []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(out, number, protowire.BytesType), value)
}

func numberField(out []byte, number protowire.Number, value int64) []byte {
	return protowire.AppendVarint(protowire.AppendTag(out, number, protowire.VarintType), uint64(value))
}

// Write writes s as the session id under home and returns its database path.
// It replaces what an earlier call wrote, as Grok Build does when a session
// grows.
func Write(t testing.TB, home, id string, s Session) string {
	t.Helper()
	dir := filepath.Join(home, "agent-host", "sessions", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"meta.json": s.Meta, "usage.json": s.Usage} {
		if body == "" {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	d := database{blobs: map[string][]byte{}}
	var root []byte
	for _, message := range s.Messages {
		root = bytesField(root, 1, d.put([]byte(message)))
	}
	for _, turn := range s.Turns {
		inner := bytesField(nil, 1, d.put(numberField(nil, 25, turn.Started)))
		for _, step := range turn.Steps {
			var body []byte
			if step.Call != "" {
				body = bytesField(nil, 57, []byte(step.Call))
				body = numberField(numberField(body, 59, step.Started), 60, step.Done)
				body = bytesField(nil, 2, body)
			} else {
				body = bytesField(nil, 1, []byte(step.Text))
				body = bytesField(nil, 1, numberField(body, 2, step.Started))
			}
			inner = bytesField(inner, 2, d.put(body))
		}
		inner = bytesField(inner, 3, []byte(turn.RequestID))
		root = bytesField(root, 8, d.put(bytesField(nil, 1, inner)))
	}
	for _, archive := range s.Archives {
		var body []byte
		for _, message := range archive.Messages {
			body = bytesField(body, 1, d.put([]byte(message)))
		}
		body = bytesField(body, 4, d.put([]byte(archive.Summary)))
		root = bytesField(root, 13, d.put(body))
	}
	manifest := []byte(`{"latestRootBlobIdHex":"` + hex.EncodeToString(d.put(root)) + `"}`)
	path := filepath.Join(dir, "session.sqlite")
	WriteDatabase(t, path, manifest, d.blobs)
	return path
}

// WriteDatabase writes a store with the given manifest and blobs, so a test
// can make one that is damaged.
func WriteDatabase(t testing.TB, path string, manifest []byte, blobs map[string][]byte) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE IF NOT EXISTS ItemTable (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB)`)
	exec(`CREATE TABLE IF NOT EXISTS cursorDiskKV (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB)`)
	exec(`INSERT INTO ItemTable VALUES ('agentHost:sessionManifest', ?)`, manifest)
	for id, blob := range blobs {
		exec(`INSERT INTO cursorDiskKV VALUES (?, ?)`, "agentKv:blob:"+id, blob)
	}
}
