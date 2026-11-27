package server

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"
)

// sseKeepalive is how often an idle event stream sends a comment line. It is a
// variable so tests can shorten it.
var sseKeepalive = 15 * time.Second

// subscriberBuffer is how many events a stream can fall behind before new
// events for it are dropped. A client that reconnects gets a fresh state event.
const subscriberBuffer = 16

// event is one Server-Sent Event: a name and a JSON payload.
type event struct {
	name string
	data []byte
}

// hub fans events out to every connected stream.
type hub struct {
	mu   sync.Mutex
	subs map[chan event]struct{}
}

func newHub() *hub {
	return &hub{subs: make(map[chan event]struct{})}
}

// Publish sends an event named name, with data encoded as JSON, to every
// connected stream. It never blocks: a stream whose buffer is full misses the event.
func (h *hub) Publish(name string, data any) {
	payload, err := json.Marshal(data)
	if err != nil {
		log.Printf("sse: encode %s event: %v", name, err)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- event{name: name, data: payload}:
		default:
		}
	}
}

func (h *hub) subscribe() chan event {
	ch := make(chan event, subscriberBuffer)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch
}

func (h *hub) unsubscribe(ch chan event) {
	h.mu.Lock()
	delete(h.subs, ch)
	h.mu.Unlock()
}

// handleEvents serves GET /events as a Server-Sent Events stream. It opens with
// a state event, so the client fetches current data, then relays published
// events and sends a keepalive comment while idle. The stream ends when the
// client disconnects or the server stops.
func (m *Manager) handleEvents(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")

	ch := m.hub.subscribe()
	defer m.hub.unsubscribe(ch)

	// A stream opened with a session cookie ends with that session (logout,
	// rotation, revoke, expiry). Streams opened with a Bearer value, or while
	// no token is set, are not tied to one.
	var sessionEnded <-chan struct{}
	sid := ""
	if hash := m.tokenHash(); hash != "" {
		_, sid = m.authSt.credential(r, hash)
	}
	if sid != "" {
		var cancel func()
		sessionEnded, cancel = m.authSt.watch(sid)
		defer cancel()
	}

	if _, err := fmt.Fprint(w, "event: state\ndata: {}\n\n"); err != nil {
		return
	}
	if err := rc.Flush(); err != nil {
		return
	}

	keepalive := time.NewTicker(sseKeepalive)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-m.stopCh:
			return
		case <-sessionEnded:
			return
		case ev := <-ch:
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.name, ev.data); err != nil {
				return
			}
			if err := rc.Flush(); err != nil {
				return
			}
		case <-keepalive.C:
			if sid != "" && !m.authSt.validSession(sid) {
				return // expired
			}
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			if err := rc.Flush(); err != nil {
				return
			}
		}
	}
}
