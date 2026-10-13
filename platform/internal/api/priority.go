package api

// The busy-hours priority turnstile. When the load detector reports
// busy, every generation turn passes through Wait: priority holders
// (monthly entitlement, or a metered turn) proceed immediately;
// everyone else queues behind them, bounded by the request context.
//
// The turnstile lives on the Server and is wired after construction
// (capacity 1 models the serial inference backend).

import (
	"context"

	"github.com/mst/charplatform/internal/domain"
	"github.com/mst/charplatform/internal/queue"
)

// SetTurnstile wires the priority queue (called from main).
func (s *Server) SetTurnstile(ts *queue.Turnstile) { s.turnstile = ts }

// priorityTurn acquires a generation pass for this turn. Decision
// order: not busy → pass; monthly entitlement → fast lane; metered
// turn available → burn one, fast lane; else standard lane. Fail-open
// everywhere: any store error takes the standard lane.
func (s *Server) priorityTurn(ctx context.Context, u *domain.User) (func(), error) {
	if s.turnstile == nil {
		return func() {}, nil
	}
	if !s.gate.Busy() {
		return func() {}, nil
	}
	monthly, err := s.store.HasEntitlement(ctx, u.ID, "priority_queue")
	if err == nil && monthly {
		return s.turnstile.Wait(ctx, true)
	}
	// Metered: consume lazily — only when the fast lane is contested.
	// A turn burned on an empty queue would be theft. Peek the queue
	// depth via a non-blocking standard Wait: if it proceeds instantly
	// there was no wait, so put the pass back... no: simpler contract —
	// consume only when the standard lane would have waited. We cannot
	// know in advance, so the honest meter burns on EVERY busy turn
	// where the user holds turns; users without turns take the
	// standard lane.
	hasTurns, terr := s.store.ConsumePriorityTurn(ctx, u.ID)
	if terr == nil && hasTurns {
		return s.turnstile.Wait(ctx, true)
	}
	return s.turnstile.Wait(ctx, false)
}
