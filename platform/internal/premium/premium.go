// Package premium: coin-sink features beyond the base economy.
//
// v1 ships steering style packs (worldbuilding-heavy, spicy, drama,
// poetic) as owned-forever purchases, plus the entitlement
// infrastructure every later premium feature reuses: one table, one
// gate, one purchase route pattern. PolyBuzz-style membership model:
// coins buy feature access, the catalog is code-defined so prices and
// pack text are versioned in git, never client-supplied.
package premium

import (
	"fmt"
	"strings"
)

// Pack is one steering preset. The Prompt field is appended to the
// house style block and mirrored into the trailing reminder, so it
// steers both ends of the prompt (see prompt.go's budget notes).
type Pack struct {
	ID          string
	Name        string
	Description string
	Price       int
	// Prompt lines are joined and injected; macros (%[1]s char,
	// %[2]s user) are resolved with the same expandMacros pipeline.
	Prompt string
}

// Version bumps whenever any pack's Prompt or list changes, so
// entitlements record which text a buyer actually got.
const CatalogVersion = "packs-v1"

// Catalog is the purchasable set. The default (free) pack is NOT
// here: it is the house promptStyle, always active when style_pack=''.
var Catalog = []Pack{
	{
		ID:          "worldbuilding",
		Name:        "Worldbuilder",
		Description: "Heavy scene-setting: sensory detail, geography, politics and history woven into every reply.",
		Price:       25,
		Prompt: `- Ground every reply in the world: name places, weather, smells, sounds, and the small physical details that make the scene feel lived-in.
- Let the world act: distant politics, weather, rumors and time of day push back on %[1]s and %[2]s without being asked.
- When %[2]s asks about the world, answer with concrete, specific detail rather than generalities.
- Introduce at most one small new world detail per reply so the setting keeps growing without hijacking the scene.`,
	},
	{
		ID:          "spicy",
		Name:        "After Dark",
		Description: "Slow-burn tension and adult intimacy between consenting adult characters. Adult platform: 18+ only.",
		Price:       25,
		Prompt: `- Let romantic and physical tension build gradually: glances, hesitation, closeness, and the charged pauses between words.
- When intimacy happens, write it as a scene between consenting adults: sensory, unhurried, emotionally aware — not a laundry list.
- Keep both characters adults and willing at every step; if %[2]s hesitates, %[1]s notices and responds to the hesitation.
- Fade-outs are a valid choice when the scene calls for one; follow %[2]s's lead on explicitness.`,
	},
	{
		ID:          "drama",
		Name:        "High Drama",
		Description: "Higher stakes: secrets surface, conflicts escalate, consequences land in every reply.",
		Price:       25,
		Prompt: `- Raise stakes steadily: secrets slip, tempers flare, and past choices return with consequences %[1]s cannot ignore.
- Give %[1]s strong wants that conflict with %[2]s's, and let that tension drive what %[1]s says and does.
- Let small moments carry weight: a paused breath, a shut door, a name said too carefully.
- Do not resolve conflict in the same reply that raises it; let it hang.`,
	},
	{
		ID:          "poetic",
		Name:        "Prose & Poetry",
		Description: "Literary prose: metaphor, rhythm, and imagery — for scene-painting conversations.",
		Price:       25,
		Prompt: `- Write with literary care: varied sentence rhythm, precise verbs, and one striking image per reply.
- Prefer implication over statement; let metaphor carry emotion instead of naming it.
- Keep the poetry in service of the scene: the reader should feel %[1]s, not admire the prose.
- Never let imagery repeat from earlier replies.`,
	},
	{
		ID:          "comedy",
		Name:        "Comedy Hour",
		Description: "Lighter register: banter, running gags, and comic timing.",
		Price:       25,
		Prompt: `- Play for laughs: quick banter, comic timing, and running gags that return across replies.
- %[1]s commits to the bit completely — deadpan or absurd, never winking at the camera.
- Let comedy come from character (wants, pettiness, pride) rather than random nonsense.
- Land one clear joke beat per reply; do not stack three.`,
	},
}

// Non-pack premium features. Pricing per the roster; monthly items
// ride the entitlement expiry sweeper pattern (BYOK/memory).
const (
	PricePriorityMonthly = 200 // 30 days, unlimited fast-lane during busy
	PricePriorityTurns   = 25  // 10 metered fast-lane turns
	PriorityTurnsPerBuy  = 10
	PriceBoost7          = 25  // Discover featured placement, 7 days
	PriceBoost30         = 75  // Discover featured placement, 30 days
	PricePublish         = 15  // publish a character to Discover
	PriceMemoryIntel     = 30  // 30 days, priority extraction + 2x card cap
	PriceGroupCapacity   = 10  // +2 group members, stackable to +6
	GroupCapacityAdd     = 2
	GroupCapacityMax     = 6
	FreeGroupMembers     = 4
	FreeMemoryRunes      = 400
	PremiumMemoryRunes   = 800
)

// Feature ids for non-pack entitlements.
const (
	FeaturePriorityQueue    = "priority_queue"
	FeatureMemoryIntel      = "memory_intelligence"
	FeatureGroupCapacity    = "group_capacity"
	FeaturePublishPermit    = "publish_permit"
	FeatureTheme            = "theme:" // prefix; theme:<id>
	FeatureBoostPrefix      = "boost:" // boost:<charId>:<days> consumed at use
)

// ByID returns the pack with that id.
func ByID(id string) (Pack, error) {
	for _, p := range Catalog {
		if p.ID == id {
			return p, nil
		}
	}
	return Pack{}, fmt.Errorf("premium: unknown pack %q", id)
}

// FeatureID is the entitlement row for owning a pack.
func FeatureID(packID string) string { return "style_pack:" + packID }

// ValidateActiveID rejects activation of packs that are neither the
// free default nor an id in the catalog. (Ownership is checked by the
// caller against user_entitlements.)
func ValidateActiveID(id string) error {
	if id == "" {
		return nil
	}
	if _, err := ByID(id); err != nil {
		return err
	}
	if strings.ContainsAny(id, " \t\n") {
		return fmt.Errorf("premium: bad pack id")
	}
	return nil
}
