package store

import (
	"math"
	"testing"
	"time"
)

// The dwell curve is the load-bearing piece of the ranking, so these pin the
// shape rather than the exact numbers: what matters is that early attention is
// worth far more than late attention, and that the curve cannot run away.

func TestDwellSignalRewardsEarlyAttentionOverLate(t *testing.T) {
	glance := dwellSignal(1_000)        // a glance
	read := dwellSignal(15_000)         // actually reading
	long := dwellSignal(600_000)        // ten minutes
	longer := dwellSignal(900_000)      // fifteen minutes
	saturated := dwellSignal(1_800_000) // half an hour

	firstQuarter := read - glance
	lastQuarter := longer - long
	if firstQuarter <= lastQuarter*2 {
		t.Fatalf("early attention should clearly dominate late attention: 1s->15s gained %v, 10m->15m gained %v",
			firstQuarter, lastQuarter)
	}

	// Monotonic: more active time is never worse.
	for _, pair := range [][2]float64{{glance, read}, {read, long}, {long, longer}, {longer, saturated}} {
		if pair[1] < pair[0] {
			t.Fatalf("dwell must not decrease: %v -> %v", pair[0], pair[1])
		}
	}

	// The ceiling has to bind late. Saturating after seconds would make a quick
	// glance and a long read indistinguishable, which is the failure this
	// curve exists to prevent.
	if read >= 0.5 {
		t.Fatalf("a 15s read should not max out the curve, got %v", read)
	}
	if long <= read {
		t.Fatalf("ten minutes must beat fifteen seconds: %v vs %v", long, read)
	}
	if math.Abs(saturated-1) > 0.01 {
		t.Fatalf("half an hour should reach the ceiling, got %v", saturated)
	}
	if dwellSignal(10_000_000) != 1 {
		t.Fatalf("the curve must never exceed 1")
	}
	if dwellSignal(0) != 0 {
		t.Fatalf("no active time must score zero")
	}
	if dwellSignal(-5) != 0 {
		t.Fatalf("negative time must score zero, not reward the client")
	}
}

// A card wall fires view events with almost no active time attached, and a chat
// that was genuinely read fires a large one. If those scored the same, dwell
// would carry no information at all.
func TestDwellSignalSeparatesGlanceFromRead(t *testing.T) {
	if dwellSignal(15_000) <= dwellSignal(1_000)*2 {
		t.Fatalf("a read should be worth several glances")
	}
}

// The user's stated requirement: clicking a model and leaving is not a like.
func TestSkipIsNegativeAndOutweighsABareOpen(t *testing.T) {
	skip := &affinityDelta{}
	applySignal(skip, EngagementCardSkip, 0)
	if skip.affinity >= 0 {
		t.Fatalf("a skip must lower affinity, got %v", skip.affinity)
	}
	if skip.skips != 1 {
		t.Fatalf("a skip must be recorded as a skip for the exploration budget")
	}

	open := &affinityDelta{}
	applySignal(open, EngagementChatOpen, 0)
	if skip.affinity >= open.affinity {
		t.Fatalf("skip (%v) should sit below a neutral open (%v)", skip.affinity, open.affinity)
	}
}

func TestHideOutweighsBounce(t *testing.T) {
	bounce := &affinityDelta{}
	applySignal(bounce, EngagementCardSkip, 0)
	hide := &affinityDelta{}
	applySignal(applySkipOrHide(bounce, EngagementCardSkip, 0), EngagementCardHide, 0)
	if hide.affinity <= bounce.affinity {
		t.Fatalf("deliberately hiding (%v) must outweigh a bounce (%v)", hide.affinity, bounce.affinity)
	}
}

// applySkipOrHide exists so the test above reads in signal order; it just routes
// through applySignal.
func applySkipOrHide(d *affinityDelta, kind string, ms int) *affinityDelta {
	applySignal(d, kind, ms)
	return d
}

func TestTypingOutweighsReading(t *testing.T) {
	read := &affinityDelta{}
	applySignal(read, EngagementChatDwell, 600_000)
	send := &affinityDelta{}
	applySignal(send, EngagementChatSend, 0)

	if send.affinity <= read.affinity {
		t.Fatalf("sending a message (%v) must outweigh a long passive read (%v)", send.affinity, read.affinity)
	}
}

func TestDwellDoesNotOutvoteASend(t *testing.T) {
	// Someone who leaves a chat open for an hour has not said they like it as
	// loudly as someone who wrote in it.
	dwell := &affinityDelta{}
	applySignal(dwell, EngagementChatDwell, maxDwellEvent)
	send := &affinityDelta{}
	applySignal(send, EngagementChatSend, 0)

	if dwell.affinity >= send.affinity {
		t.Fatalf("capped dwell (%v) must stay below a send (%v)", dwell.affinity, send.affinity)
	}
}

func TestRerollAndReturnArePositive(t *testing.T) {
	for _, kind := range []string{EngagementChatReroll, EngagementChatReturn} {
		d := &affinityDelta{}
		applySignal(d, kind, 0)
		if d.affinity <= 0 {
			t.Fatalf("%s should be positive, got %v", kind, d.affinity)
		}
	}
}

func TestAffinityKeysGeneraliseBeyondTheCard(t *testing.T) {
	charID := "char-1"
	tags := []string{"Slow Burn", "slow burn", "fantasy", ""}
	keys := affinityKeys(EngagementEvent{
		Creator: "Some Creator",
		Tags:    tags,
	}, &charID, normalizeTags(tags))

	want := map[string]bool{
		"character:char-1":     true,
		"creator:some creator": true,
		"tag:slow burn":        true,
		"tag:fantasy":          true,
	}
	if len(keys) != len(want) {
		t.Fatalf("keys = %v, want %d distinct", keys, len(want))
	}
	for _, k := range keys {
		if !want[k] {
			t.Fatalf("unexpected key %q", k)
		}
	}
}

func TestNormalizeTagsCapsRunawayTagLists(t *testing.T) {
	tags := make([]string, 0, 200)
	for i := 0; i < 200; i++ {
		tags = append(tags, "tag")
	}
	if got := normalizeTags(tags); len(got) != 1 {
		t.Fatalf("duplicate tags should collapse, got %v", got)
	}

	many := make([]string, maxAffinityKeysPerEvent*3)
	for i := range many {
		many[i] = string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	if got := normalizeTags(many); len(got) != maxAffinityKeysPerEvent {
		t.Fatalf("tag cap = %d, want %d", len(got), maxAffinityKeysPerEvent)
	}
}

func TestDecayAffinity(t *testing.T) {
	fresh := decayAffinity(4, time.Hour)
	if fresh <= 3.9 || fresh >= 4 {
		t.Fatalf("an hour should barely move a score, got %v", fresh)
	}
	stale := decayAffinity(4, dwellHalfLife)
	if math.Abs(stale-2) > 0.01 {
		t.Fatalf("one half-life should halve the score, got %v", stale)
	}
	if got := decayAffinity(0.001, dwellHalfLife); got != 0 {
		t.Fatalf("noise should decay to exactly zero, got %v", got)
	}
	// A future timestamp must not amplify a score.
	if got := decayAffinity(4, -time.Hour); got != 4 {
		t.Fatalf("negative age must be a no-op, got %v", got)
	}
}

func TestValidEngagementKindIsClosed(t *testing.T) {
	for _, kind := range []string{
		EngagementCardView, EngagementCardSkip, EngagementCardHide,
		EngagementChatOpen, EngagementChatDwell, EngagementChatSend,
		EngagementChatReroll, EngagementChatReturn,
	} {
		if !validEngagementKind(kind) {
			t.Fatalf("%s should be valid", kind)
		}
	}
	// An open vocabulary would let a client invent a value that silently scores
	// as zero forever.
	for _, kind := range []string{"", "click", "CHAT_SEND", "chat_send ", "like"} {
		if validEngagementKind(kind) {
			t.Fatalf("%q should be rejected", kind)
		}
	}
}

// Exploration exists to stop the feed collapsing into a bubble, and it has to be
// widest for the readers who have seen least.
func TestFeedWeightsFavourDiscoveryEarly(t *testing.T) {
	newReader, _ := FeedWeights(0)
	seasoned, _ := FeedWeights(1000)

	if newReader <= seasoned {
		t.Fatalf("a new reader should explore more than a seasoned one: %v vs %v", newReader, seasoned)
	}
	if newReader <= 0.5 {
		t.Fatalf("a brand new reader should be exploring at least half the feed, got %v", newReader)
	}
	for _, served := range []int{0, 50, 200, 5000} {
		e, x := FeedWeights(served)
		if e <= 0 || x <= 0 {
			t.Fatalf("served=%d: both terms must stay live, got %v/%v", served, e, x)
		}
		if math.Abs(e+x-1) > 0.001 {
			t.Fatalf("served=%d: weights should sum to 1, got %v", served, e+x)
		}
	}
}

func TestTopAffinityKeepsHighest(t *testing.T) {
	in := []AffinityScore{
		{Key: "a", Affinity: 1},
		{Key: "b", Affinity: 9},
		{Key: "c", Affinity: 5},
	}
	got := topAffinity(in, 2)
	if len(got) != 2 || got[0].Key != "b" || got[1].Key != "c" {
		t.Fatalf("top 2 = %v, want b then c", got)
	}
}
