package api

import (
	"context"
	"strings"

	"github.com/mst/charplatform/internal/api/stoatcompat"
)

// Models implements the compatibility facade's generator contract.
//
// The list is the allowlist, not the backend's advertisement, and that ordering
// matters: the allowlist exists precisely because a backend will happily serve
// the base tag behind a paid alias, and offering that in a picker would let
// someone pick heavy inference and be billed as if they had not.
//
// A configured model the backend cannot currently serve is reported as
// unavailable rather than hidden, so a picker can grey it out instead of making
// it look like the model does not exist.
func (s *Server) Models(_ context.Context) ([]stoatcompat.ModelOption, error) {
	names := s.cfg.ModelAllow
	if len(names) == 0 {
		names = []string{s.cfg.ModelDefault}
	}
	out := make([]stoatcompat.ModelOption, 0, len(names))
	seen := map[string]bool{}
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" || seen[strings.ToLower(name)] {
			continue
		}
		seen[strings.ToLower(name)] = true
		canonical := name
		if s.cfg.ModelAllowEnforce {
			if resolved, err := s.allowlist.canonical(name); err == nil {
				canonical = resolved
			}
		}
		option := stoatcompat.ModelOption{
			ID:   canonical,
			Cost: s.gate.TurnCost(canonical),
		}
		// Priced on the canonical name, since that is the name a turn will run
		// under. Classifying the alias instead would mislabel the cost of every
		// model whose alias differs from what the backend reports.
		option.Heavy = s.cfg.IsHeavyModel(canonical)
		option.Default = strings.EqualFold(strings.TrimSpace(s.cfg.ModelDefault), name)
		out = append(out, option)
	}
	// Serve the default first: it is what a chat uses until someone chooses.
	for i := range out {
		if out[i].Default {
			out[0], out[i] = out[i], out[0]
			break
		}
	}
	return out, nil
}
