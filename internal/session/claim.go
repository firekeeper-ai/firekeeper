package session

import (
	"sort"
	"time"
)

// claimTolerance allows for ps reporting elapsed time in whole seconds and
// for the gap between a process starting and its session being written.
const claimTolerance = 5 * time.Second

// claimant is a process looking for its session among those of its working
// directory.
type claimant struct {
	// index is the caller's own index of the process.
	index   int
	started time.Time
	// known is false when the start time can't be read; nothing is claimed.
	known bool
	// resumes is set for a process told to continue its directory's latest
	// session rather than start one.
	resumes bool
}

// claimable is when a session was created and last updated.
type claimable struct{ created, updated time.Time }

// claimSessions guesses which session each process of one working directory
// runs, claiming each session at most once. sessions are newest first. It
// returns the session's position keyed by claimant.index.
//   - A process that resumes gets the newest session that existed when it
//     started, even if it was last updated before then.
//   - Any other gets only a session updated after it started, newest process
//     first, so a week-old session isn't shown as running.
//
// Resuming processes go first, so a newer plain one in the same directory
// isn't handed the session they resumed.
func claimSessions(processes []claimant, sessions []claimable) map[int]int {
	sort.SliceStable(processes, func(i, j int) bool {
		if processes[i].resumes != processes[j].resumes {
			return processes[i].resumes
		}
		return processes[i].started.After(processes[j].started)
	})
	taken := make([]bool, len(sessions))
	out := make(map[int]int)
	for _, p := range processes {
		if !p.known {
			continue
		}
		for i, s := range sessions {
			if taken[i] {
				continue
			}
			if p.resumes {
				if s.created.After(p.started.Add(claimTolerance)) {
					continue // created after this process started
				}
			} else if s.updated.Before(p.started.Add(-claimTolerance)) {
				continue // not touched since this process started
			}
			taken[i] = true
			out[p.index] = i
			break
		}
	}
	return out
}
