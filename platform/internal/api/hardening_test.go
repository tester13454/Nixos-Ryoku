package api

import (
	"testing"
)

// Ledger sources are an allowlist, not an echo: the network name arrives
// from the client, and the financial audit trail must not contain
// attacker-chosen strings.
func TestCheckpointLedgerSourceAllowlist(t *testing.T) {
	for in, want := range map[string]string{
		"":                                      "rewarded",
		"rewarded":                              "rewarded",
		"linkvertise":                           "linkvertise",
		"mock":                                  "mock",
		"LinkVertise":                           "linkvertise",
		"  rewarded ":                           "rewarded",
		"evil-net":                              "rewarded",
		"rewarded'); DROP TABLE coin_ledger;--": "rewarded",
	} {
		if got := checkpointLedgerSource(in); got != want {
			t.Errorf("checkpointLedgerSource(%q) = %q, want %q", in, got, want)
		}
	}
}
