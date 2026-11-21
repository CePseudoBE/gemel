package ingest

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// maxStatusErrorBytes keeps one noisy error from bloating the status page.
const maxStatusErrorBytes = 512

// Status counts what one source or collector stored and skipped; recording on a nil Status does nothing.
type Status struct {
	mu          sync.Mutex
	name        string
	kind        string
	lastSuccess time.Time
	lastErrorAt time.Time
	lastError   string
	stored      int
	skipped     int
}

// NewStatus returns an empty Status for the source or collector name of the given kind.
func NewStatus(name, kind string) *Status {
	return &Status{name: name, kind: kind}
}

func (s *Status) recordStored(n int, at time.Time) {
	if s == nil || n == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stored += n
	s.lastSuccess = at
}

// recordFailure counts skipped readings that will never be stored; a failed write that will be retried skips none.
func (s *Status) recordFailure(skipped int, err error, at time.Time) {
	if s == nil || err == nil {
		return
	}
	message := err.Error()
	if len(message) > maxStatusErrorBytes {
		message = strings.ToValidUTF8(message[:maxStatusErrorBytes], "") + "..."
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.skipped += skipped
	s.lastError = message
	s.lastErrorAt = at
}

// StatusReport is the JSON form of a Status.
type StatusReport struct {
	Name        string    `json:"name"`
	Kind        string    `json:"kind"`
	LastSuccess time.Time `json:"lastSuccess,omitzero"`
	LastError   string    `json:"lastError,omitempty"`
	LastErrorAt time.Time `json:"lastErrorAt,omitzero"`
	Stored      int       `json:"stored"`
	Skipped     int       `json:"skipped"`
}

// Report returns a copy of the counters.
func (s *Status) Report() StatusReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	return StatusReport{
		Name: s.name, Kind: s.kind, LastSuccess: s.lastSuccess, LastError: s.lastError,
		LastErrorAt: s.lastErrorAt, Stored: s.stored, Skipped: s.skipped,
	}
}

// StatusHandler serves the reports of statuses as a JSON array sorted by name.
func StatusHandler(statuses []*Status) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reports := make([]StatusReport, 0, len(statuses))
		for _, s := range statuses {
			reports = append(reports, s.Report())
		}
		slices.SortFunc(reports, func(a, b StatusReport) int { return strings.Compare(a.Name, b.Name) })
		w.Header().Set("Content-Type", "application/json")
		// lastError can quote payload text, so browsers must never sniff the response as HTML.
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(reports)
	})
}
