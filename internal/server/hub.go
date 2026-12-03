package server

import (
	"log"
	"time"

	"github.com/gorilla/websocket"
)

// Hub maintains the set of active clients and broadcasts messages to them.
type Hub struct {
	clients map[*websocket.Conn]bool

	broadcast  chan delivery
	register   chan *websocket.Conn
	unregister chan *websocket.Conn
}

type delivery struct {
	target  *websocket.Conn
	message Message
}

// NewHub initializes and returns a new Hub instance.
func NewHub() *Hub {
	return &Hub{
		clients:    make(map[*websocket.Conn]bool),
		broadcast:  make(chan delivery),
		register:   make(chan *websocket.Conn),
		unregister: make(chan *websocket.Conn),
	}
}

// Run is the main event loop for the Hub, managing client registration and message broadcasting.
func (h *Hub) Run() {
	for {
		select {
		case client := <-h.register:
			h.clients[client] = true
			log.Println("[Server] WebSocket client connected.")
		case client := <-h.unregister:
			if _, ok := h.clients[client]; ok {
				delete(h.clients, client)
				client.Close()
				log.Println("[Server] WebSocket client disconnected.")
			}

		case message := <-h.broadcast:
			for client := range h.clients {
				if message.target != nil && message.target != client {
					continue
				}
				client.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if err := client.WriteJSON(message.message); err != nil {
					log.Printf("[Server] WebSocket broadcast error: %v", err)
					client.Close()
					delete(h.clients, client)
				}
			}
		}
	}
}

// Broadcast enqueues a message for delivery to all connected WebSocket clients.
func (h *Hub) Broadcast(msg Message) {
	h.broadcast <- delivery{message: msg}
}
