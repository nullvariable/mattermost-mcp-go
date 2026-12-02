package tailauth

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"io"
	"log"
	"mime"
	"net/http"
	"strings"
	"sync"
)

type Session interface {
	http.Handler
	Close() error
}
type sessionEntry struct {
	owner   string
	session Session
}

// Handler adds authentication and session ownership around SDK HTTP transports.
// Its factory must use a server-lifetime context, not a request context.
type Handler struct {
	who      WhoIs
	rules    []string
	create   func(string) (Session, error)
	mu       sync.Mutex
	sessions map[string]sessionEntry
	closed   bool
}

func NewHandler(who WhoIs, rules []string, create func(string) (Session, error)) *Handler {
	return &Handler{who: who, rules: rules, create: create, sessions: map[string]sessionEntry{}}
}
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	id, e := identify(r.Context(), h.who, r.RemoteAddr)
	if e != nil || !Allowed(id, h.rules) {
		log.Print("[tsnet] inbound denied: unknown or disallowed tailnet identity")
		http.Error(w, "Forbidden", 403)
		return
	}
	if r.URL.Path != "/mcp" {
		http.NotFound(w, r)
		return
	}
	if _, ok := r.Header["Origin"]; ok {
		http.Error(w, "Forbidden", 403)
		return
	}
	if r.Method != "POST" && r.Method != "GET" && r.Method != "DELETE" {
		w.Header().Set("Allow", "GET, POST, DELETE")
		http.Error(w, "Method not allowed", 405)
		return
	}
	if r.Method != "DELETE" && !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		http.Error(w, "Accept must include text/event-stream", 406)
		return
	}
	if r.Method == "POST" {
		typ, _, e := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if e != nil || typ != "application/json" {
			http.Error(w, "Content-Type must be application/json", 415)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	}
	if v := r.Header.Get("Mcp-Protocol-Version"); v != "" && v != "2025-11-25" && v != "2025-06-18" && v != "2025-03-26" && v != "2024-11-05" {
		http.Error(w, "Unsupported protocol version", 400)
		return
	}
	sid := r.Header.Get("Mcp-Session-Id")
	if sid != "" {
		h.mu.Lock()
		s, ok := h.sessions[sid]
		if ok && s.owner == id.ID && r.Method == "DELETE" {
			delete(h.sessions, sid)
		}
		h.mu.Unlock()
		if !ok || s.owner != id.ID {
			http.Error(w, "Unknown session", 404)
			return
		}
		if r.Method == "DELETE" {
			s.session.Close()
			w.WriteHeader(200)
			return
		}
		s.session.ServeHTTP(w, r)
		return
	}
	if r.Method != "POST" {
		http.Error(w, "Session required", 400)
		return
	}
	// Do not retain sessions for arbitrary calls or malformed initialization.
	body, e := io.ReadAll(r.Body)
	if e != nil {
		http.Error(w, "Invalid or oversized request", 413)
		return
	}
	var init struct {
		Method string
		ID     json.RawMessage
	}
	if json.Unmarshal(body, &init) != nil || init.Method != "initialize" || len(init.ID) == 0 || string(init.ID) == "null" {
		http.Error(w, "Initialize required", 400)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	h.mu.Lock()
	if h.closed || len(h.sessions) >= 128 {
		h.mu.Unlock()
		http.Error(w, "Too many sessions or shutting down", 503)
		return
	}
	sid = rand.Text()
	s, e := h.create(sid)
	if e != nil {
		h.mu.Unlock()
		http.Error(w, "MCP session failed", 500)
		return
	}
	h.sessions[sid] = sessionEntry{owner: id.ID, session: s}
	h.mu.Unlock()
	s.ServeHTTP(w, r)
	if w.Header().Get("Mcp-Session-Id") == "" {
		h.mu.Lock()
		delete(h.sessions, sid)
		h.mu.Unlock()
		s.Close()
	}
}
func (h *Handler) Close() {
	h.mu.Lock()
	h.closed = true
	entries := h.sessions
	h.sessions = map[string]sessionEntry{}
	h.mu.Unlock()
	for _, s := range entries {
		s.session.Close()
	}
}
