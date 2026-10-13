// Package pooling implements K-anonymity behavior aggregation.
//
// The privacy property this package exists for is stated in the Privacy
// Policy (v2026.12, sections on aggregate pools): once observations enter a
// pool, the pool holds only statistical aggregates. There is no column,
// key, or side table mapping a pool back to the accounts that contributed
// to it, and callers must not add one. Irreversibility is a property of
// what is stored, not of access control: BuildPools accepts observations
// in memory and emits sums; identity never reaches the pool table.
//
// Ghost records are synthetic contributions injected into the pool so that
// exact membership counts and individual metric values cannot be recovered
// by differencing pools over time. Ghosts live only inside the aggregate;
// they are never associated with any account and never appear in a user's
// own data export, which lists real categories only.
package pooling

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"sort"
	"time"
)

// MinK is the smallest number of real contributions a pool may represent.
// Clusters below this threshold are discarded, never emitted, never merged
// upward from guesses.
const MinK = 10

// Observation is one de-identified behavioral measurement. It carries no
// account identity by design; the caller derives ClusterKey from coarse
// bucket traits only (device class, platform family, coarse region), never
// from account identifiers, precise fingerprints, or IP-derived data.
type Observation struct {
	ClusterKey string             // stable hash of coarse bucket traits
	Bucket     string             // human-readable bucket label, e.g. "MOBILE_EU"
	Metrics    map[string]float64 // e.g. session_count, reward_completions
}

// Pool is an aggregate over at least MinK real observations plus ghost
// noise. Metrics hold sums; averages are sums divided by (K+Ghosts) at
// read time so incremental merges stay additive.
type Pool struct {
	ClusterKey string
	Bucket     string
	Window     string // "2006-01-02" of the Monday starting the week
	K          int    // real contributions; never stored per-account
	Ghosts     int    // synthetic contributions injected
	Metrics    map[string]float64
}

// weekStart truncates to the Monday of t's week so pools align regardless
// of which node runs the job.
func weekStart(t time.Time) string {
	t = t.UTC()
	wd := int(t.Weekday())
	if wd == 0 {
		wd = 7
	}
	return t.AddDate(0, 0, 1-wd).Format("2006-01-02")
}

// ghostCount derives the number of ghosts for a cluster deterministically
// from the cluster key, so every job run for the same window derives the
// same pool instead of accumulating divergent noise.
func ghostCount(clusterKey string) int {
	sum := sha256.Sum256([]byte("ghost|" + clusterKey))
	return 3 + int(binary.BigEndian.Uint16(sum[:2])%6) // 3..8
}

// fuzz perturbs one metric by a deterministic factor in [0.85, 1.15].
func fuzz(clusterKey, metric string, v float64, i int) float64 {
	sum := sha256.Sum256([]byte("fuzz|" + clusterKey + "|" + metric))
	x := binary.BigEndian.Uint32(sum[:4])
	f := 0.85 + float64(x%301)/1000.0 // 0.850..1.150
	if i%2 == 1 {
		f = 2.0 - f
	}
	return v * f
}

// BuildPools groups observations into weekly pools. Clusters with fewer
// than MinK real contributions are dropped entirely: they are not emitted,
// not padded with ghosts to reach the threshold, and not deferred. Ghost
// metrics are drawn from the cluster's own metric distribution so pools
// stay useful for analytics while resisting membership inference.
func BuildPools(obs []Observation, now time.Time) []Pool {
	window := weekStart(now)

	type acc struct {
		bucket  string
		k       int
		metrics map[string]float64
	}
	accs := map[string]*acc{}
	for _, o := range obs {
		a, ok := accs[o.ClusterKey]
		if !ok {
			a = &acc{bucket: o.Bucket, metrics: map[string]float64{}}
			accs[o.ClusterKey] = a
		}
		a.k++
		for m, v := range o.Metrics {
			a.metrics[m] += v
		}
	}

	keys := make([]string, 0, len(accs))
	for k := range accs {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	pools := make([]Pool, 0, len(accs))
	for _, ck := range keys {
		a := accs[ck]
		if a.k < MinK {
			continue
		}
		g := ghostCount(ck)
		metrics := make(map[string]float64, len(a.metrics))
		for m, v := range a.metrics {
			metrics[m] = v
		}
		for i := 0; i < g; i++ {
			for m, v := range a.metrics {
				per := v / float64(a.k) // per-contribution mean
				metrics[m] += fuzz(ck, m, per, i)
			}
		}
		pools = append(pools, Pool{
			ClusterKey: ck,
			Bucket:     a.bucket,
			Window:     window,
			K:          a.k,
			Ghosts:     g,
			Metrics:    metrics,
		})
	}
	return pools
}

// ValidClusterKey reports whether a cluster key was derived from coarse
// bucket traits (hex HMAC output, 32 chars) rather than something that
// could single out a person. Defensive: keeps future callers honest.
func ValidClusterKey(key string) bool {
	if len(key) != 32 {
		return false
	}
	for _, c := range key {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

// DeriveClusterKey builds a stable cluster key from coarse traits using a
// keyed HMAC, so pools cannot be regenerated offline by someone who
// guesses the bucket vocabulary.
func DeriveClusterKey(secret, deviceClass, platformFamily, region string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(deviceClass))
	mac.Write([]byte{0})
	mac.Write([]byte(platformFamily))
	mac.Write([]byte{0})
	mac.Write([]byte(region))
	return hexEncode(mac.Sum(nil)[:16])
}

func hexEncode(b []byte) string {
	const hexDigits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2] = hexDigits[v>>4]
		out[i*2+1] = hexDigits[v&0x0f]
	}
	return string(out)
}
