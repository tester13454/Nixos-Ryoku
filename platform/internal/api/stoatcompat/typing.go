package stoatcompat

import (
	"context"
	"encoding/json"
	"time"

	"github.com/coder/websocket"
)

// typingHeartbeat is how often a start-typing frame is re-emitted while a
// reply is being generated. The client drops a typer 4s after its last
// start frame, and model turns routinely take longer, so generation holds
// the indicator with a heartbeat instead of a single shot.
const typingHeartbeat = 3 * time.Second

// emitTyping broadcasts a ChannelStartTyping or ChannelStopTyping frame for
// one character in one room. Shapes match the protocol exactly: the client
// keys typers by (channel id, user id).
func (f *Facade) emitTyping(ctx context.Context, selfCompat, channelCompat, userCompat, typ string) {
	payload, err := json.Marshal(map[string]any{
		"type": typ,
		"id":   channelCompat,
		"user": userCompat,
	})
	if err != nil {
		f.log.Error("stoatcompat marshal typing", "err", err)
		return
	}
	f.hub.Broadcast(selfCompat, func(ws *websocket.Conn) error {
		return ws.Write(ctx, websocket.MessageText, payload)
	})
}

// holdTyping refreshes an already-announced typer until stop is closed.
// The first announcement is always emitted synchronously by the caller so a
// fast reply can never reorder stop before start. The heartbeat shares the
// request context, so a dropped send cannot leak the goroutine: Done always
// fires at the latest.
func (f *Facade) holdTyping(ctx context.Context, selfCompat, channelCompat, userCompat string, stop <-chan struct{}) {
	t := time.NewTicker(typingHeartbeat)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-stop:
			return
		case <-t.C:
			f.emitTyping(ctx, selfCompat, channelCompat, userCompat, "ChannelStartTyping")
		}
	}
}
