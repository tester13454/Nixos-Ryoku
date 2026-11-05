package store

import (
	"context"
	"encoding/json"
	"fmt"
)

// SecurityAuditEntry is one row in the append-only security_audit stream.
//
// It is deliberately narrow: identity of the actor (when the HTTP layer knows
// it), the action, the affected entity, a coarse outcome, and structured detail
// that never carries secrets or raw network identifiers. The Aegis watcher
// tails this table; row-level triggers also mirror changes the application did
// not explicitly log.
type SecurityAuditEntry struct {
	ActorID   string
	ActorRole string
	Action    string
	Target    string
	Outcome   string
	Detail    map[string]any
}

// AppendSecurityAudit writes one audit row. The caller should treat failure as
// a signal worth logging but not as a reason to fail the user-facing action:
// the trigger mirror is a second witness, and enforcement_log remains the
// operator-facing trail.
func (s *Store) AppendSecurityAudit(ctx context.Context, e SecurityAuditEntry) error {
	if e.Action == "" {
		return fmt.Errorf("security audit: action is required")
	}
	if e.Outcome == "" {
		e.Outcome = "success"
	}
	detail := e.Detail
	if detail == nil {
		detail = map[string]any{}
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		return fmt.Errorf("security audit detail: %w", err)
	}
	_, err = s.pool.Exec(ctx, `
INSERT INTO security_audit (actor_id, actor_role, action, target, outcome, detail)
VALUES ($1, $2, $3, $4, $5, $6)`,
		e.ActorID, e.ActorRole, e.Action, e.Target, e.Outcome, raw)
	if err != nil {
		return fmt.Errorf("append security audit: %w", err)
	}
	return nil
}
