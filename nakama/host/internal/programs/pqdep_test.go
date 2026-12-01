package programs

// github.com/lib/pq is required in go.mod for the PostgreSQL package of task T2b
// (nakama/host/internal/pg), which is built on a separate branch. This blank import keeps
// `go mod tidy -diff` (CI) clean until that package imports it; delete this file at merge.
import _ "github.com/lib/pq"
