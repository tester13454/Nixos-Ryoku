package stoatcompat

import (
	"encoding/json"
	"net"
	"net/http"
	"strings"

	"github.com/coder/websocket"

	"github.com/mst/charplatform/internal/domain"
)

// Per-chat model choice.
//
// A character chat can be pinned to a model, which is what makes "use the strong
// model for this one" possible on a deployment that also has to run cheaply
// enough for everyday use. The field itself is not new -- conversations have
// carried a model since before the compatibility facade existed -- but nothing
// ever wrote it, so every turn silently used the deployment default.
//
// Only the pin lives here. Which models exist, what they cost, and which is
// default all belong to the generator, so the picker cannot offer something
// generation would refuse.

// handleModels lists the models a chat may be pinned to.
func (f *Facade) handleModels(w http.ResponseWriter, r *http.Request) {
	if _, ok := f.sessionUser(r); !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	if f.gen == nil {
		writeJSON(w, http.StatusOK, map[string]any{"models": []any{}})
		return
	}
	options, err := f.gen.Models(r.Context())
	if err != nil {
		f.fail(w, "list models", err)
		return
	}
	out := make([]any, 0, len(options))
	for _, m := range options {
		out = append(out, map[string]any{
			"_id": m.ID, "name": m.ID, "heavy": m.Heavy,
			"cost": m.Cost, "default": m.Default,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": out})
}

// handleEditChannel accepts the model pin.
//
// The client's own channel editor sends `name`, so the payload is read
// field-by-field and anything absent is left alone. A PATCH that names a model
// the generator does not offer is refused rather than stored: a pin generation
// would reject turns every time is worse than no pin.
func (f *Facade) handleEditChannel(w http.ResponseWriter, r *http.Request) {
	u, ok := f.sessionUser(r)
	if !ok {
		compatErr(w, http.StatusUnauthorized, "Unauthenticated")
		return
	}
	conv, ok := f.resolveChannel(r, u)
	if !ok {
		compatErr(w, http.StatusNotFound, "UnknownChannel")
		return
	}
	var req struct {
		Name  *string `json:"name"`
		Model *string `json:"model"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<16))
	defer r.Body.Close()
	if err := dec.Decode(&req); err != nil {
		compatErr(w, http.StatusBadRequest, "InvalidChannel")
		return
	}
	if req.Model == nil && req.Name == nil {
		compatErr(w, http.StatusBadRequest, "InvalidChannel")
		return
	}
	ctx := r.Context()

	if req.Model != nil {
		model := strings.TrimSpace(*req.Model)
		if model != "" {
			if f.gen == nil {
				compatErr(w, http.StatusServiceUnavailable, "GenerationUnavailable")
				return
			}
			allowed, err := f.gen.Models(ctx)
			if err != nil {
				f.fail(w, "list models", err)
				return
			}
			if !modelOffered(allowed, model) {
				compatErr(w, http.StatusBadRequest, "UnknownModel")
				return
			}
		}
		if err := f.store.SetConversationModel(ctx, u.ID, conv.ID, model); err != nil {
			compatErr(w, http.StatusNotFound, "UnknownChannel")
			return
		}
	}
	if req.Name != nil {
		title := strings.TrimSpace(*req.Name)
		if title == "" || len([]rune(title)) > 100 {
			compatErr(w, http.StatusBadRequest, "InvalidChannel")
			return
		}
		if _, err := f.store.UpdateConversation(ctx, u.ID, conv.ID, title, ""); err != nil {
			compatErr(w, http.StatusBadRequest, "InvalidChannel")
			return
		}
	}

	conv, err := f.store.ConversationForUser(ctx, u.ID, conv.ID)
	if err != nil {
		compatErr(w, http.StatusNotFound, "UnknownChannel")
		return
	}
	owner, isGroup := roomFiling(conv)
	directName, directDesc := "", ""
	if !isGroup && owner != "" {
		if c, err := f.store.CharacterForUser(ctx, u.ID, owner); err == nil {
			directName = c.Name
			directDesc = strings.TrimSpace(c.Description)
		}
	}
	dto, err := f.channelDTO(ctx, u.ID, *conv, owner, directName, directDesc, isGroup)
	if err != nil {
		f.fail(w, "project channel", err)
		return
	}
	f.broadcastChannelUpdate(r, u, dto)
	writeJSON(w, http.StatusOK, dto)
}

// modelOffered reports whether the generator will run a named model.
func modelOffered(options []ModelOption, want string) bool {
	for _, o := range options {
		if strings.EqualFold(o.ID, want) {
			return true
		}
	}
	return false
}

// broadcastChannelUpdate tells every live socket about the change, so a second
// tab does not keep showing the old model.
func (f *Facade) broadcastChannelUpdate(r *http.Request, u *domain.User, dto map[string]any) {
	chID, _ := dto["_id"].(string)
	if chID == "" {
		return
	}
	self, err := f.store.CompatID(r.Context(), "user", u.ID, f.now())
	if err != nil {
		return
	}
	payload, err := json.Marshal(map[string]any{
		"type": "ChannelUpdate", "id": chID, "data": map[string]any{"model": dto["model"]},
	})
	if err != nil {
		return
	}
	f.hub.Broadcast(self, func(ws *websocket.Conn) error {
		return ws.Write(r.Context(), websocket.MessageText, payload)
	})
}

// peerIP extracts the client address for billing.
//
// X-Forwarded-For is deliberately not trusted, matching the rule used by the
// rate limiter: the service is tailnet-bound and no proxy in front of it sets the
// header, so honouring it would let a caller forge a pricing tier.
func peerIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	trusted := ip != nil && ip.IsLoopback() ||
		(ip != nil && isTailscaleCGNAT(ip) &&
			(r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")))
	if trusted {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			last := strings.TrimSpace(parts[len(parts)-1])
			if p := net.ParseIP(last); p != nil {
				return p.String()
			}
		}
		if xr := r.Header.Get("X-Real-IP"); xr != "" {
			if p := net.ParseIP(xr); p != nil {
				return p.String()
			}
		}
	}
	return host
}

func isTailscaleCGNAT(ip net.IP) bool {
	_, cidr, err := net.ParseCIDR("100.64.0.0/10")
	if err != nil {
		return false
	}
	return cidr.Contains(ip)
}
