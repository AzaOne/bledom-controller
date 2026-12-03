// Package server provides HTTP and WebSocket services for the BLEDOM controller.
package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/pprof"
	"net/url"
	"strings"

	"bledom-controller/internal/core"
	"bledom-controller/internal/lua"
	"bledom-controller/internal/scheduler"

	"github.com/gorilla/websocket"
)

// ClientConn defines an interface for a WebSocket connection, facilitating testing.
type ClientConn interface {
	WriteJSON(v interface{}) error
}

// incomingCommand represents the raw JSON structure of commands received via WebSockets.
type incomingCommand struct {
	Token   string                 `json:"token"`
	Type    string                 `json:"type"`
	Payload map[string]interface{} `json:"payload"`
}

// Server manages the HTTP and WebSocket endpoints and handles client coordination.
type Server struct {
	Hub        *Hub
	luaEngine  *lua.Engine
	httpServer *http.Server

	eventBus       *core.EventBus
	commandChannel core.CommandChannel
	state          *core.State
	scheduler      *scheduler.Scheduler

	webFilesDir    string
	allowedOrigins []string
	editorToken    string
	upgrader       websocket.Upgrader
}

// NewServer creates and initializes a new Server instance.
func NewServer(luaEngine *lua.Engine, eb *core.EventBus, st *core.State, sched *scheduler.Scheduler, cmdChan core.CommandChannel, port string, webFilesDir string, allowedOrigins []string, enablePprof bool, editorToken string) (*Server, error) {
	hub := NewHub()
	go hub.Run()

	s := &Server{
		Hub:            hub,
		luaEngine:      luaEngine,
		eventBus:       eb,
		state:          st,
		scheduler:      sched,
		commandChannel: cmdChan,

		webFilesDir:    webFilesDir,
		allowedOrigins: allowedOrigins,
		editorToken:    editorToken,
	}

	// Initialize WebSocket upgrader with standard buffers
	s.upgrader = websocket.Upgrader{
		ReadBufferSize:  512,
		WriteBufferSize: 512,
		CheckOrigin: func(r *http.Request) bool {
			origin := r.Header.Get("Origin")
			if len(s.allowedOrigins) == 0 {
				scheme := "http"
				if r.TLS != nil {
					scheme = "https"
				}
				parsed, err := url.Parse(origin)
				return err == nil && parsed.Scheme == scheme && strings.EqualFold(parsed.Host, r.Host) && parsed.User == nil && parsed.Path == "" && parsed.RawQuery == "" && parsed.Fragment == ""
			}
			for _, allowed := range s.allowedOrigins {
				if strings.EqualFold(origin, allowed) {
					return true
				}
			}
			log.Printf("[Server] WebSocket connection blocked: Origin '%s' not in allowed list.", origin)
			return false
		},
	}

	mux := http.NewServeMux()
	staticHandler, staticSource, err := newStaticHandler(s.webFilesDir)
	if err != nil {
		return nil, err
	}
	mux.Handle("/", staticHandler)
	mux.HandleFunc("/ws", s.handleWebSocket)
	if enablePprof {
		registerPprof(mux)
		log.Println("[Server] pprof enabled at /debug/pprof/")
	}
	s.httpServer = &http.Server{Addr: ":" + port, Handler: mux}
	log.Printf("[Server] Serving web UI from %s", staticSource)

	// Subscribe to internal events to broadcast them to clients
	go s.listenEvents()

	return s, nil
}

func registerPprof(mux *http.ServeMux) {
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	mux.Handle("/debug/pprof/allocs", pprof.Handler("allocs"))
	mux.Handle("/debug/pprof/block", pprof.Handler("block"))
	mux.Handle("/debug/pprof/goroutine", pprof.Handler("goroutine"))
	mux.Handle("/debug/pprof/heap", pprof.Handler("heap"))
	mux.Handle("/debug/pprof/mutex", pprof.Handler("mutex"))
	mux.Handle("/debug/pprof/threadcreate", pprof.Handler("threadcreate"))
}

// listenEvents subscribes to the event bus and broadcasts relevant events to all connected WebSocket clients.
func (s *Server) listenEvents() {
	if s.eventBus == nil {
		return
	}

	sub := s.eventBus.Subscribe(
		core.StateChangedEvent,
		core.DeviceConnectedEvent,
		core.PatternChangedEvent,
		core.PowerChangedEvent,
		core.ColorChangedEvent,
	)

	for event := range sub {
		switch event.Type {
		case core.DeviceConnectedEvent:
			s.Hub.Broadcast(NewMessage("ble_status", event.Payload))
		case core.StateChangedEvent:
			s.Hub.Broadcast(NewMessage("device_state", event.Payload))
		case core.PatternChangedEvent:
			s.Hub.Broadcast(NewMessage("pattern_status", event.Payload))
		case core.PowerChangedEvent:
			s.Hub.Broadcast(NewMessage("power_update", event.Payload))
		case core.ColorChangedEvent:
			s.Hub.Broadcast(NewMessage("color_update", event.Payload))
		}
	}
}

// ListenAndServe starts the HTTP server.
func (s *Server) ListenAndServe() error {
	return s.httpServer.ListenAndServe()
}

// Shutdown gracefully stops the HTTP server.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.httpServer.Shutdown(ctx)
}

// handleWebSocket upgrades HTTP connections to WebSocket and handles client communication.
func (s *Server) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("[Server] WebSocket upgrade error: %v", err)
		return
	}
	defer conn.Close()

	if s.state != nil {
		st := s.state.Clone()

		// Send initial BLE connection status
		_ = conn.WriteJSON(NewMessage("ble_status", map[string]interface{}{
			"connected": st.IsConnected,
			"rssi":      st.RSSI,
		}))

		// Send initial device state
		hex := fmt.Sprintf("#%02X%02X%02X", st.ColorR, st.ColorG, st.ColorB)
		_ = conn.WriteJSON(NewMessage("device_state", map[string]interface{}{
			"isOn":       st.Power,
			"r":          st.ColorR,
			"g":          st.ColorG,
			"b":          st.ColorB,
			"hex":        hex,
			"brightness": st.Brightness,
			"speed":      st.Speed,
		}))

		// Send initial running pattern
		_ = conn.WriteJSON(NewMessage("pattern_status", map[string]interface{}{
			"running": st.RunningPattern,
		}))
	}

	// Send available pattern list
	patterns, err := s.luaEngine.GetPatternList()
	if err == nil {
		_ = conn.WriteJSON(NewMessage("pattern_list", patterns))
	}

	// Send current schedule list
	if s.scheduler != nil {
		_ = conn.WriteJSON(NewMessage("schedule_list", s.scheduler.GetAll()))
	}

	_ = conn.WriteJSON(NewMessage("editor_access", map[string]bool{"available": s.editorToken != ""}))
	s.Hub.register <- conn
	unlocked := false
	reply := func(kind string, payload any) {
		s.Hub.broadcast <- delivery{target: conn, message: NewMessage(kind, payload)}
	}

	defer func() {
		s.Hub.unregister <- conn
	}()

	for {
		// Read incoming message from client
		_, msgBytes, err := conn.ReadMessage()
		if err != nil {
			break
		}

		var rawCmd incomingCommand
		if err := json.Unmarshal(msgBytes, &rawCmd); err != nil {
			log.Printf("[Server] Error unmarshalling client command: %v", err)
			continue
		}

		switch core.CommandType(rawCmd.Type) {
		case "unlockEditor":
			unlocked = s.editorToken != "" && subtle.ConstantTimeCompare([]byte(rawCmd.Token), []byte(s.editorToken)) == 1
			reply("editor_access", map[string]bool{"available": s.editorToken != "", "unlocked": unlocked})
			if !unlocked {
				reply("command_error", "Editor access denied")
			}
			continue
		case core.CmdSavePatternCode, core.CmdGetPatternCode, core.CmdDeletePattern:
			if !unlocked {
				reply("command_error", "Unlock the pattern editor first")
				continue
			}
		}
		// Wrap as internal command and send to orchestrator
		cmd := core.Command{
			Type:    core.CommandType(rawCmd.Type),
			Payload: rawCmd.Payload, Reply: reply,
		}

		if s.commandChannel != nil {
			s.commandChannel <- cmd
		}
	}
}
