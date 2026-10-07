package stoatcompat

import (
	"context"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	"github.com/mst/charplatform/internal/domain"
)

// defaultGrant covers permission bits 0..39, every grant the fork's UI
// checks (view, send, react, edit, pin). It fits exactly in a JSON number so
// the client's BigInt conversion is lossless. The caller is server owner on
// every projected server anyway, which the SDK short-circuits to full
// rights; this value only keeps the "potentially restricted" hint quiet.
const defaultGrant = int64(1)<<40 - 1

// ready is the wire shape of the Stoat Ready event: the full world snapshot
// the fork hydrates on connect. Built fresh per connection from live storage
// so a reconnect always replays current state.
type ready struct {
	Users    []any `json:"users"`
	Servers  []any `json:"servers"`
	Channels []any `json:"channels"`
	Members  []any `json:"members"`
	Emojis   []any `json:"emojis"`
}

// projector carries the per-connection compat IDs so one platform row always
// maps to one protocol ID within a Ready payload.
type projector struct {
	f    *Facade
	ctx  context.Context
	now  time.Time
	self string // compat user id
	// charUser maps platform character id -> compat character-user id.
	charUser map[string]string
	// chars maps platform character id -> card, for display names.
	chars map[string]domain.Character
}

// selfDTO projects the account owner: the identity the fork treats as
// "me" (relationship User drives client.user selection on Ready).
func (f *Facade) selfDTO(ctx context.Context, u *domain.User) (map[string]any, string, error) {
	now := f.now()
	self, err := f.store.CompatID(ctx, "user", u.ID, now)
	if err != nil {
		return nil, "", err
	}
	name := strings.TrimSpace(u.DisplayName)
	if name == "" {
		name = u.Email
		if i := strings.Index(name, "@"); i > 0 {
			name = name[:i]
		}
	}
	f.recordAvatar(self, name)
	return map[string]any{
		"_id":           self,
		"username":      name,
		"discriminator": discriminator(u.ID),
		"relationship":  "User",
		"online":        true,
		"avatar":        avatarFile(self),
	}, self, nil
}

// charUserDTO projects one character as a bot user owned by the caller. The
// bot flag is load-bearing, not decorative: the fork's permission model only
// grants SendMessage in a 1:1 room when a bot participates, so without it
// every direct room would render read-only.
func (f *Facade) charUserDTO(ctx context.Context, selfCompat string, c domain.Character) (map[string]any, string, error) {
	cu, err := f.store.CompatID(ctx, "character-user", c.ID, f.now())
	if err != nil {
		return nil, "", err
	}
	f.recordAvatar(cu, c.Name)
	return map[string]any{
		"_id":           cu,
		"username":      c.Name,
		"discriminator": discriminator("character-user:" + c.ID),
		"relationship":  "None",
		"online":        true,
		"bot":           map[string]any{"owner": selfCompat},
		"avatar":        avatarFile(cu),
	}, cu, nil
}

// avatarFile returns the deterministic File DTO Stoat needs to compose an
// avatar URL via features.autumn.url. The id is the *compat-user* id for both
// regular users and characters, so the lookup/icon path is shared and only
// avatar *contents* differ.
func avatarFile(compatID string) map[string]any {
	return map[string]any{
		"_id":          compatID,
		"tag":          "avatars",
		"filename":     "avatar.svg",
		"metadata":     map[string]any{"type": "Image", "width": 128, "height": 128},
		"content_type": "image/svg+xml",
		"size":         256,
	}
}

func (f *Facade) buildReady(ctx context.Context, u *domain.User) (*ready, error) {
	now := f.now()
	selfDTO, self, err := f.selfDTO(ctx, u)
	if err != nil {
		return nil, err
	}
	p := &projector{f: f, ctx: ctx, now: now, self: self,
		charUser: map[string]string{}, chars: map[string]domain.Character{}}
	users := []any{selfDTO}

	chars, err := f.store.ListCharacters(ctx, u.ID, 200)
	if err != nil {
		return nil, err
	}
	charByID := map[string]domain.Character{}
	for _, c := range chars {
		dto, cu, err := f.charUserDTO(ctx, self, c)
		if err != nil {
			return nil, err
		}
		p.charUser[c.ID] = cu
		p.chars[c.ID] = c
		charByID[c.ID] = c
		users = append(users, dto)
	}

	convs, err := f.store.Conversations(ctx, u.ID, 200)
	if err != nil {
		return nil, err
	}

	out := &ready{Users: users, Servers: []any{}, Channels: []any{}, Members: []any{}, Emojis: []any{}}
	// serverChannels groups conversation channels under their character.
	serverChannels := map[string][]string{}
	directOf := map[string][]string{}
	groupOf := map[string][]string{}
	for _, c := range convs {
		participants := c.CharacterIDs
		if c.Kind != domain.ConversationGroup && c.CharacterID != nil && *c.CharacterID != "" {
			participants = []string{*c.CharacterID}
		}
		known := participants[:0:0]
		for _, id := range participants {
			if _, ok := charByID[id]; ok {
				known = append(known, id)
			}
		}
		// Every conversation projects as a TextChannel: the fork's server
		// sidebar, permission model, and channel settings are built around
		// server text channels, while DM/Group types belong to the home
		// view our product does not use. Group semantics (multiple
		// speakers) ride on message authorship and server membership, not
		// on the channel type.
		owner, isGroup := roomFiling(&c)
		ch, err := p.channel(c, owner, isGroup)
		if err != nil {
			return nil, err
		}
		out.Channels = append(out.Channels, ch)
		chID := ch["_id"].(string)
		if owner == "" {
			continue
		}
		serverChannels[owner] = append(serverChannels[owner], chID)
		if isGroup {
			groupOf[owner] = append(groupOf[owner], chID)
		} else {
			directOf[owner] = append(directOf[owner], chID)
		}
		// Group rooms additionally appear under every other participant's
		// server so each character's workspace shows its shared rooms.
		if isGroup {
			for _, id := range known {
				if id == owner {
					continue
				}
				serverChannels[id] = append(serverChannels[id], chID)
				groupOf[id] = append(groupOf[id], chID)
			}
		}
	}

	joined := now.UTC().Format(time.RFC3339)
	for _, c := range chars {
		chans := serverChannels[c.ID]
		// A character with no live conversation is not a chat. Emitting it as a
		// server anyway would leave a portrait in the rail that opens onto
		// nothing -- exactly what deleting a chat is supposed to remove.
		if len(chans) == 0 {
			continue
		}
		srv, err := f.store.CompatID(ctx, "server", c.ID, now)
		if err != nil {
			return nil, err
		}
		cats := []any{}
		if len(directOf[c.ID]) > 0 {
			cats = append(cats, map[string]any{
				"id": "chats", "title": "Chats", "channels": directOf[c.ID],
			})
		}
		if len(groupOf[c.ID]) > 0 {
			cats = append(cats, map[string]any{
				"id": "groups", "title": "Group chats", "channels": groupOf[c.ID],
			})
		}
		desc := strings.TrimSpace(c.Description)
		out.Servers = append(out.Servers, map[string]any{
			"_id":                      srv,
			"owner":                    self,
			"name":                     c.Name,
			"description":              desc,
			"channels":                 chans,
			"categories":               cats,
			"default_permissions":      defaultGrant,
			"approximate_member_count": 1 + len(p.roster(c.ID, convs)),
			"icon":                     avatarFile(p.charUser[c.ID]),
		})
		out.Members = append(out.Members, map[string]any{
			"_id":       map[string]any{"server": srv, "user": self},
			"joined_at": joined,
		})
		for _, cu := range p.roster(c.ID, convs) {
			out.Members = append(out.Members, map[string]any{
				"_id":       map[string]any{"server": srv, "user": cu},
				"joined_at": joined,
			})
		}
	}
	return out, nil
}

// roster returns the compat character-user ids that share at least one room
// with the given character (including itself), in first-seen order.
func (p *projector) roster(charID string, convs []domain.Conversation) []string {
	seen := map[string]bool{}
	var out []string
	add := func(id string) {
		if cu, ok := p.charUser[id]; ok && !seen[cu] {
			seen[cu] = true
			out = append(out, cu)
		}
	}
	add(charID)
	for _, c := range convs {
		ids := c.CharacterIDs
		if c.Kind != domain.ConversationGroup && c.CharacterID != nil {
			ids = []string{*c.CharacterID}
		}
		hit := false
		for _, id := range ids {
			if id == charID {
				hit = true
				break
			}
		}
		if !hit {
			continue
		}
		for _, id := range ids {
			add(id)
		}
	}
	return out
}

// channel projects one conversation as a server TextChannel. Direct rooms
// take the peer's name and carry the character's card description so the
// client can render an intro card on first open; group and legacy rooms take
// the conversation title.
func (p *projector) channel(c domain.Conversation, owner string, isGroup bool) (map[string]any, error) {
	directName := ""
	directDesc := ""
	if !isGroup && owner != "" {
		directName = p.chars[owner].Name
		directDesc = strings.TrimSpace(p.chars[owner].Description)
	}
	return p.f.channelDTO(p.ctx, c.UserID, c, owner, directName, directDesc, isGroup)
}

// channelDTO renders one conversation as a server TextChannel DTO. owner is
// the platform character id the room is filed under (empty for legacy rooms
// with no roster); directName/directDesc name and introduce 1:1 rooms.
func (f *Facade) channelDTO(ctx context.Context, userID string, c domain.Conversation, owner, directName, directDesc string, isGroup bool) (map[string]any, error) {
	chID, err := f.store.CompatID(ctx, "channel", c.ID, f.now())
	if err != nil {
		return nil, err
	}
	var last *string
	if latest, err := f.store.LatestVisibleMessageID(ctx, userID, c.ID); err != nil {
		return nil, err
	} else if latest != "" {
		compat, err := f.messageCompatID(ctx, userID, c.ID, latest)
		if err != nil {
			return nil, err
		}
		last = &compat
	}
	name := strings.TrimSpace(c.Title)
	if isGroup || name == "" || name == "New chat" {
		if !isGroup && directName != "" {
			name = directName
		} else if name == "" || name == "New chat" {
			name = "Group chat"
		}
	}
	var server *string
	if owner != "" {
		srv, err := f.store.CompatID(ctx, "server", owner, f.now())
		if err != nil {
			return nil, err
		}
		server = &srv
	}
	var description *string
	if !isGroup && directDesc != "" {
		description = &directDesc
	}
	dto := map[string]any{
		"channel_type":    "TextChannel",
		"_id":             chID,
		"server":          server,
		"name":            name,
		"description":     description,
		"nsfw":            false,
		"last_message_id": last,
	}
	// The pinned model travels with the channel so a client can show what is
	// selected. An empty value means the deployment default is in use.
	dto["model"] = strings.TrimSpace(c.Model)
	return dto, nil
}

// discriminator derives a stable Stoat-style 4-digit tag from an opaque key.
// It is presentation only and carries no identity semantics.
func discriminator(key string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(key))
	return fmt.Sprintf("%04d", h.Sum32()%9000+1000)
}
