package gate

import (
	"encoding/json"
	"os"
	"sync"
	"time"
)

// QuietSignal decides whether the load-based quiet window is open.
//
// The hysteresis and the measurements live in inference-load.nix, which writes
// a verdict file on a timer. This reads it. The gap this closes is why the
// detector used to have no effect on anything: it computed a careful verdict,
// printed it to stdout that nobody consumed, and the gate read a static env
// flag instead.
//
// A verdict that cannot be read, or that has gone stale, reads as "not quiet".
// Quiet hours multiply a user's turn allowance, so the failure mode has to be
// the ordinary metered one rather than the generous one.
type QuietSignal struct {
	path   string
	maxAge time.Duration
	now    func() time.Time

	mu      sync.Mutex
	cached  bool
	checked time.Time
	// interval bounds how often the file is re-read. Every turn re-stat'ing the
	// filesystem would be wasteful on the hot path.
	interval time.Duration
}

// NewQuietSignal returns a quiet-hours predicate backed by a verdict file.
// maxAge is how old that file may be before it stops counting; after that the
// window closes.
func NewQuietSignal(path string, maxAge time.Duration) func() bool {
	s := &QuietSignal{
		path:     path,
		maxAge:   maxAge,
		now:      time.Now,
		interval: 5 * time.Second,
	}
	return s.Quiet
}

// Quiet reports whether the quiet window is currently open.
func (q *QuietSignal) Quiet() bool {
	q.mu.Lock()
	defer q.mu.Unlock()

	now := q.now()
	if now.Sub(q.checked) < q.interval {
		return q.cached
	}
	q.checked = now
	q.cached = q.read(now)
	return q.cached
}

func (q *QuietSignal) read(now time.Time) bool {
	if q.path == "" {
		return false
	}
	info, err := os.Stat(q.path)
	if err != nil {
		return false
	}
	if q.maxAge > 0 && now.Sub(info.ModTime()) > q.maxAge {
		// The detector stopped running. Treat the window as closed rather than
		// trusting a verdict that stopped being maintained.
		return false
	}
	raw, err := os.ReadFile(q.path)
	if err != nil {
		return false
	}
	// Busy is a pointer so a verdict that omits the key is distinguishable from
	// one that says false. Decoding straight into a bool would make a truncated
	// or wrong-shaped file read as "idle", which grants the larger allowance
	// precisely when the detector has stopped reporting.
	var v struct {
		Busy *bool `json:"busy"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return false
	}
	if v.Busy == nil {
		return false
	}
	// busy means loaded, so quiet is its inverse.
	return !*v.Busy
}
