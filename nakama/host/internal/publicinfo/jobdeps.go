package publicinfo

import "context"

// Job is the supervisor's job interface (spec §2.4.2, package supervisor, task T2b), copied here
// because T2b is built in parallel with this package.
//
// MERGE: once nakama/host/internal/supervisor exists, replace this declaration with
//
//	type Job = supervisor.Job
//
// (and import it). The method sets are identical, so values of this type already satisfy
// supervisor.Job and callers need no change.
type Job interface {
	Name() string
	Run(ctx context.Context) error // long-running; restarted with backoff 5s..5min on error/return
}
