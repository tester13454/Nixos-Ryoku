package gate

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeVerdict(t *testing.T, path, body string, age time.Duration) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if age > 0 {
		old := time.Now().Add(-age)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
}

func TestQuietSignalReadsVerdict(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		body string
		want bool
	}{
		// The detector reports "busy" under load, so quiet is its inverse.
		{"loaded means not quiet", `{"busy":true}`, false},
		{"idle means quiet", `{"busy":false}`, true},
		{"extra fields are tolerated", `{"busy":false,"gpu_busy":3,"load1":0.1}`, true},
		{"malformed json is not quiet", `not json at all`, false},
		{"empty file is not quiet", ``, false},
		// A missing field decodes to false, which would wrongly read as idle.
		{"missing busy key is not quiet", `{"gpu_busy":3}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name)
			writeVerdict(t, path, tc.body, 0)
			q := &QuietSignal{path: path, maxAge: time.Hour, now: time.Now, interval: 0}
			if got := q.Quiet(); got != tc.want {
				t.Fatalf("Quiet() = %v, want %v for %s", got, tc.want, tc.body)
			}
		})
	}
}

// Quiet hours multiply a user's allowance, so every way of failing to learn the
// verdict must land on "not quiet". Anything else silently grants extra turns.
func TestQuietSignalFailsClosed(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "never-written.json")
	q := &QuietSignal{path: missing, maxAge: time.Hour, now: time.Now, interval: 0}
	if q.Quiet() {
		t.Fatal("a missing verdict file must read as not quiet")
	}

	empty := &QuietSignal{path: "", maxAge: time.Hour, now: time.Now, interval: 0}
	if empty.Quiet() {
		t.Fatal("an unconfigured signal must read as not quiet")
	}
}

// A detector that stops running must not leave unlimited turns switched on.
func TestQuietSignalIgnoresStaleVerdict(t *testing.T) {
	path := filepath.Join(t.TempDir(), "verdict.json")
	writeVerdict(t, path, `{"busy":false}`, 45*time.Minute)

	fresh := &QuietSignal{path: path, maxAge: time.Hour, now: time.Now, interval: 0}
	if !fresh.Quiet() {
		t.Fatal("a verdict inside maxAge should count")
	}

	stale := &QuietSignal{path: path, maxAge: time.Minute, now: time.Now, interval: 0}
	if stale.Quiet() {
		t.Fatal("a verdict older than maxAge must not keep the window open")
	}
}

// The predicate sits on the turn hot path, so it caches between reads rather
// than stat-ing the filesystem per turn.
func TestQuietSignalCachesBetweenChecks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "verdict.json")
	writeVerdict(t, path, `{"busy":false}`, 0)

	now := time.Now()
	q := &QuietSignal{path: path, maxAge: time.Hour, now: func() time.Time { return now }, interval: time.Minute}
	if !q.Quiet() {
		t.Fatal("expected quiet on the first read")
	}

	// Flip the file to busy. Inside the cache interval the answer must not move.
	writeVerdict(t, path, `{"busy":true}`, 0)
	if !q.Quiet() {
		t.Fatal("the cached value should be reused inside the interval")
	}

	// Past the interval it re-reads and sees the change.
	now = now.Add(2 * time.Minute)
	if q.Quiet() {
		t.Fatal("the verdict should be re-read once the interval elapses")
	}
}
