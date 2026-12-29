// Command claude-projects-probe is temporary: it reports the shape of the
// Claude project API replies, to be removed before this branch merges.
//
// It makes read-only requests to api.anthropic.com with the stored Claude
// Code login, as `backfill --claude-cloud` does, and prints status codes,
// field names, and value types. It never prints values, except the kind of an
// id (such as session_) and the API's own error text.
//
//	go run ./cmd/claude-projects-probe [session_id]
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/firekeeper-ai/firekeeper/internal/transcript/claudecloud"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, "find home directory")
		os.Exit(1)
	}
	creds, err := claudecloud.LoadCredentials(ctx, home)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	session := ""
	if len(os.Args) > 1 {
		if session, err = claudecloud.ParseSessionID(os.Args[1]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	claudecloud.Probe(ctx, claudecloud.NewClient(creds), session, os.Stdout)
}
