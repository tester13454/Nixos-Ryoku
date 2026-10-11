// Package ingress decides what a login attempt may do before a session
// is minted: standard grant, device quarantine, or capacity rejection.
//
// Pure (no DB, no clock): the handlers supply counts and seen-flags from
// the stores, so every row of the decision matrix is unit-testable. The
// quarantine itself (rows, worker, resolution) lives in the store and the
// quarantine package; this package only answers "which door".
package ingress

// Outcomes of ingress evaluation.
const (
	// Allow mints a standard session.
	Allow = "allow"
	// Quarantine mints a restricted session plus a pending inspection row.
	Quarantine = "quarantine"
	// RejectMaxDevices refuses the login: the account is out of slots.
	RejectMaxDevices = "reject_max_devices"
)

// Tunables. CoinsAtRisk marks accounts holding enough value to bother
// stealing; MaxDevicesPerAccount bounds concurrent device slots. Both
// are constants, not knobs: relaxing either re-opens the marketplace
// handoff this gate exists to close.
const (
	CoinsAtRisk          int64 = 15
	MaxDevicesPerAccount       = 3
)

// Input is everything evaluation needs, assembled by the caller.
type Input struct {
	// Coins is the account balance (source of truth: users.coins).
	Coins int64
	// DeviceCount is len(DeviceHashesForUser). Unknown (-1) when the
	// devices store is unreachable.
	DeviceCount int
	// SeenDevice reports whether the incoming stable hash is already
	// registered to this account.
	SeenDevice bool
	// SeenSubnet reports whether the incoming subnet hash appears in the
	// account's recent quarantine history.
	SeenSubnet bool
}

// Evaluate maps one login attempt to its door.
//
// Order matters: capacity is checked first, so a full roster rejects
// before any hold logic runs or any row is written. Blindness
// (DeviceCount < 0, no correlation available) fails closed for rich
// accounts and open for poor ones: a marketplace buyer holds value by
// definition, while a new account on an unprovisioned deploy must still
// be able to log in.
func Evaluate(in Input) string {
	if in.DeviceCount > MaxDevicesPerAccount {
		return RejectMaxDevices
	}
	if in.Coins < CoinsAtRisk {
		return Allow
	}
	if in.DeviceCount < 0 {
		return Quarantine
	}
	if !in.SeenDevice && !in.SeenSubnet {
		return Quarantine
	}
	return Allow
}
