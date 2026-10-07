// Command refresh-card-text re-reads stored card prose from its upstream hub.
//
// Why this exists: card text used to be clipped on the way in, at 4000
// characters. A card whose description or opening scene exceeded that was stored
// cut off mid-sentence, and because nothing kept a copy of the original there was
// no way to recover the missing words from the database alone. The clip is gone,
// but the rows it damaged are still damaged, and the only place the full text
// still exists is the provider.
//
// This walks the characters that are still at the old ceiling -- the ceiling is
// the tell, since a genuinely 4000-character card is vanishingly rare -- re-reads
// each one through the same path a clone uses, and writes back any field that is
// now longer. Fields that are already longer are left alone, so the tool is safe
// to re-run and cannot roll a good row back to a worse upstream copy.
//
// Usage:
//
//	go run ./cmd/refresh-card-text [-dry-run] [-verbose]
//
// Credentials come from PLATFORM_DB_URL, as the server does.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/api/stoatcompat"
	"github.com/mst/charplatform/internal/auth"
	"github.com/mst/charplatform/internal/config"
	"github.com/mst/charplatform/internal/store"
)

// oldProseCeiling is the clip these rows were damaged by. A row sitting exactly
// at it was truncated; anything shorter was not.
const oldProseCeiling = 4000

func main() {
	dryRun := flag.Bool("dry-run", false, "report what would change without writing")
	verbose := flag.Bool("verbose", false, "log every card considered")
	flag.Parse()

	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	if err := run(context.Background(), log, *dryRun); err != nil {
		log.Error("refresh-card-text failed", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, log *slog.Logger, dryRun bool) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	st, err := store.Open(ctx, cfg.DBURL)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer st.Close()

	rows, err := st.TruncatedCardCandidates(ctx, oldProseCeiling)
	if err != nil {
		return fmt.Errorf("find candidates: %w", err)
	}
	log.Info("candidates", "count", len(rows))
	if len(rows) == 0 {
		return nil
	}

	// The facade owns the provider adapters, so the repair reads a card through
	// exactly the same path a clone does.
	facade := stoatcompat.New(st, auth.NewManager([]byte("refresh-card-text-tool"), time.Hour), log)

	var repaired, skipped, failed int
	for _, row := range rows {
		kind, ref, ok := strings.Cut(row.OwnerSource, ":")
		if !ok || strings.TrimSpace(ref) == "" {
			log.Warn("no usable provenance, skipping", "character", row.Name, "owner_source", row.OwnerSource)
			skipped++
			continue
		}

		card, reason := facade.FetchRemoteCard(ctx, kind, ref, row.OwnerSource, stoatcompat.EmptyFallback())
		if reason != "" {
			log.Warn("upstream read failed", "character", row.Name, "provider", kind, "id", ref, "reason", reason)
			failed++
			continue
		}

		// Only ever lengthen a field. A shorter upstream copy means the source
		// changed or the provider served a partial response, and overwriting a
		// good stored row with either would be worse than leaving it alone.
		// Alternate greetings are a list, so "longer" is not meaningful for
		// them; they count as a repair only when the stored card has none at all.
		greetingsMissing := len(card.AlternateGreetings) > 0 && row.AlternateGreetings == 0

		fields := []string{}
		if len([]rune(card.Description)) > len([]rune(row.Description)) {
			fields = append(fields, "description")
		}
		if len([]rune(card.FirstMes)) > len([]rune(row.FirstMes)) {
			fields = append(fields, "first_mes")
		}
		if len([]rune(card.Personality)) > len([]rune(row.Personality)) {
			fields = append(fields, "personality")
		}
		if len([]rune(card.Scenario)) > len([]rune(row.Scenario)) {
			fields = append(fields, "scenario")
		}
		if len([]rune(card.MesExample)) > len([]rune(row.MesExample)) {
			fields = append(fields, "mes_example")
		}
		if greetingsMissing {
			fields = append(fields, "alternate_greetings")
		}

		// A chat seeded from the clipped card carries the damage even once the
		// card itself has been repaired, so the two are decided separately and
		// either alone is worth a pass.
		// A greeting longer than the old ceiling is one that was clipped, so any
		// lone opening message sitting at exactly that length is the cut version.
		// RepairSeededGreetings matches on that prefix, so this does not need to
		// compare against the stored card value.
		sceneStale := len([]rune(card.FirstMes)) > oldProseCeiling

		if len(fields) == 0 && !sceneStale {
			log.Debug("nothing to repair", "character", row.Name, "provider", kind)
			skipped++
			continue
		}
		if sceneStale {
			fields = append(fields, "seeded_scenes")
		}
		log.Info("repairing", "character", row.Name, "provider", kind,
			"fields", strings.Join(fields, ","), "dry_run", dryRun)

		if !dryRun {
			if err := st.ApplyCardTextRefresh(ctx, row.ID, card); err != nil {
				log.Error("write failed", "character", row.Name, "err", err)
				failed++
				continue
			}
			// The card is fixed, but every chat created while it was clipped
			// still holds the clipped scene as its opening message.
			if n, err := st.RepairSeededGreetings(ctx, row.ID, card.FirstMes, oldProseCeiling); err != nil {
				log.Error("seeded greeting repair failed", "character", row.Name, "err", err)
			} else if n > 0 {
				log.Info("repaired opening scenes", "character", row.Name, "chats", n)
			}
		}
		repaired++
	}

	log.Info("done", "repaired", repaired, "skipped", skipped, "failed", failed, "dry_run", dryRun)
	return nil
}
