// Package mqtt provides an MQTT client for remote control and status reporting.
package mqtt

import (
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"bledom-controller/internal/config"
	"bledom-controller/internal/core"
	"bledom-controller/internal/version"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

// Client handles communication with an MQTT broker.
type Client struct {
	client     mqtt.Client
	cfg        *config.Config
	prefix     string
	generation atomic.Uint64
	inbox      chan packet
	done       chan struct{}

	eventBus        *core.EventBus
	commandChannel  core.CommandChannel
	state           *core.State
	patternListFunc func() ([]string, error)
}

// NewClient creates a new MQTT client with robust reconnection logic.
func NewClient(cfg *config.Config, eb *core.EventBus, st *core.State, cmdChan core.CommandChannel, patternListFunc func() ([]string, error)) *Client {
	if !cfg.MQTT.Enabled {
		return nil
	}

	// Format topic prefix, removing trailing slashes
	prefix := strings.TrimSuffix(cfg.MQTT.TopicPrefix, "/")

	opts := mqtt.NewClientOptions()
	opts.AddBroker(cfg.MQTT.Broker)
	opts.SetClientID(cfg.MQTT.ClientID)
	opts.SetUsername(cfg.MQTT.Username)
	opts.SetPassword(cfg.MQTT.Password)

	// --- Connection Stability Settings ---

	// KeepAlive: frequency of pinging the broker
	opts.SetKeepAlive(10 * time.Second)
	// PingTimeout: how long to wait for a ping response
	opts.SetPingTimeout(5 * time.Second)

	// AutoReconnect: automatically restore connection after drop
	opts.SetAutoReconnect(true)
	opts.SetMaxReconnectInterval(1 * time.Minute)

	// ConnectRetry: attempts to connect at startup even if broker is down (important for Docker)
	opts.SetConnectRetry(true)
	opts.SetConnectRetryInterval(5 * time.Second)

	// OrderMatters: false improves throughput by not blocking message processing order
	opts.SetOrderMatters(true)

	// LWT (Last Will and Testament): Message broker sends if we disconnect unexpectedly
	opts.SetWill(prefix+"/bridge/state", `{"state":"offline"}`, 1, true)

	c := &Client{
		cfg:    cfg,
		prefix: prefix, inbox: make(chan packet, 64), done: make(chan struct{}),
		eventBus:        eb,
		state:           st,
		commandChannel:  cmdChan,
		patternListFunc: patternListFunc,
	}

	opts.SetOnConnectHandler(c.onConnect)

	opts.SetConnectionLostHandler(func(client mqtt.Client, err error) {
		log.Printf("[MQTT] Connection lost: %v. Retrying in background...", err)
	})

	opts.SetReconnectingHandler(func(client mqtt.Client, options *mqtt.ClientOptions) {
		log.Println("[MQTT] Attempting to reconnect...")
	})

	c.client = mqtt.NewClient(opts)

	// Subscribe to internal events
	go c.listenEvents()
	go c.worker()

	return c
}

// listenEvents subscribes to the event bus and publishes state changes to MQTT.
func (c *Client) listenEvents() {
	if c.eventBus == nil {
		return
	}

	sub := c.eventBus.Subscribe(
		core.StateChangedEvent,
		core.DeviceConnectedEvent,
		core.PatternChangedEvent,
		core.PowerChangedEvent,
		core.ColorChangedEvent, core.LightUpdateCompleted, "CatalogChanged",
	)

	for {
		select {
		case <-c.done:
			return
		case e := <-sub:
			if e.Intermediate {
				continue
			}
			if e.Type == core.DeviceConnectedEvent {
				if p, ok := e.Payload.(map[string]interface{}); ok {
					online, _ := p["connected"].(bool)
					c.availability(online)
				}
			}
			if e.Type == "CatalogChanged" {
				c.catalog()
			}
			c.snapshot()
		}
	}
}

// Connect initiates the connection to the MQTT broker.
func (c *Client) Connect() error {
	if c.client == nil {
		return nil
	}
	log.Printf("[MQTT] Starting connection loop to %s...", c.cfg.MQTT.Broker)

	token := c.client.Connect()
	// Wait for the first handshake attempt.
	if token.Wait() && token.Error() != nil {
		log.Printf("[MQTT] Initial connection error: %v", token.Error())
		return token.Error()
	}

	return nil
}

// Disconnect gracefully closes the MQTT connection, sending an offline status first.
func (c *Client) Disconnect() {
	close(c.done)
	if c.client != nil && c.client.IsConnected() {
		log.Println("[MQTT] Disconnecting...")

		// 1. Explicitly send offline status before disconnecting
		token := c.client.Publish(c.prefix+"/bridge/state", 1, true, `{"state":"offline"}`)

		// Wait for publication with timeout
		if token.WaitTimeout(2 * time.Second) {
			if token.Error() != nil {
				log.Printf("[MQTT] Warning: failed to publish offline status: %v", token.Error())
			}
		} else {
			log.Println("[MQTT] Warning: timed out publishing offline status")
		}

		// 2. Close connection
		c.client.Disconnect(250)
		log.Println("[MQTT] Disconnected.")
	}
}

// Publish sends a message to a specific subtopic under the configured prefix.
func (c *Client) Publish(subtopic string, payload interface{}, retained bool) error {
	return c.publishTopic(c.prefix+"/"+subtopic, fmt.Sprint(payload), retained)
}
func (c *Client) publishTopic(topic string, body any, retain bool) error {
	if !c.client.IsConnectionOpen() {
		return fmt.Errorf("broker disconnected")
	}
	return waitToken(c.client.Publish(topic, 1, retain, body))
}
func waitToken(t mqtt.Token) error {
	if !t.WaitTimeout(5 * time.Second) {
		return fmt.Errorf("MQTT operation timed out")
	}
	return t.Error()
}
func (c *Client) PublishHADiscovery() error {
	patterns := []string{}
	if c.patternListFunc != nil {
		if list, err := c.patternListFunc(); err == nil {
			patterns = list
		} else {
			log.Printf("[MQTT] Could not get pattern list for HA Discovery: %v", err)
		}
	}

	safeID := strings.ReplaceAll(c.cfg.MQTT.ClientID, " ", "_")
	// Sanitize ID
	safeID = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			return r
		}
		return -1
	}, safeID)

	discoveryPrefix := strings.Trim(c.cfg.MQTT.HADiscoveryPrefix, "/")
	bridgeID := safeID + "_bridge"
	deviceID := safeID + "_" + c.id()
	discoveryTopic := fmt.Sprintf("%s/light/%s/light/config", discoveryPrefix, safeID)

	payload := map[string]interface{}{
		"name":      "Light",
		"unique_id": safeID + "_light",
		"object_id": safeID,
		"icon":      "mdi:led-strip",

		"schema": "json", "command_topic": c.prefix + "/" + c.id() + "/set", "state_topic": c.prefix + "/" + c.id(), "brightness": true, "brightness_scale": 100, "supported_color_modes": []string{"rgb"}, "effect": true, "effect_list": append(patterns, "IDLE"), "availability_mode": "all", "availability": []map[string]string{{"topic": c.prefix + "/bridge/state", "value_template": "{{ value_json.state }}"}, {"topic": c.prefix + "/" + c.id() + "/availability", "value_template": "{{ value_json.state }}"}},
		// device
		"device": map[string]interface{}{
			"identifiers":  []string{deviceID},
			"name":         c.id(),
			"manufacturer": "BLEDOM",
			"model":        "BLEDOM LED strip",
			"via_device":   bridgeID,
			"sw_version":   version.String(),
		},
	}

	bridgeTopic := fmt.Sprintf("%s/binary_sensor/%s_connection/config", discoveryPrefix, bridgeID)
	bridge := map[string]any{
		"name": "Bridge connection", "unique_id": bridgeID + "_connection",
		"object_id": bridgeID + "_connection", "device_class": "connectivity",
		"entity_category": "diagnostic", "state_topic": c.prefix + "/bridge/state",
		"value_template": "{{ value_json.state }}", "payload_on": "online", "payload_off": "offline",
		"device": map[string]any{
			"identifiers": []string{bridgeID}, "name": "BLEDOM Controller",
			"manufacturer": "AzaOne", "model": "BLEDOM BLE Agent", "sw_version": version.String(),
		},
	}
	bridgePayload, err := json.Marshal(bridge)
	if err != nil {
		return err
	}
	if err := c.publishTopic(bridgeTopic, bridgePayload, true); err != nil {
		return err
	}
	jsonPayload, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return c.publishTopic(discoveryTopic, jsonPayload, true)
}

type packet struct {
	topic, body string
	session     uint64
}

func (c *Client) id() string { return c.cfg.MQTT.DeviceID }
func (c *Client) json(topic string, v any, retain bool) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.Publish(topic, string(b), retain)
}
func (c *Client) availability(on bool) error {
	v := "offline"
	if on {
		v = "online"
	}
	return c.json(c.id()+"/availability", map[string]string{"state": v}, true)
}
func (c *Client) snapshot() error {
	s := c.state.LightSnapshot()
	power := "OFF"
	if s.Power {
		power = "ON"
	}
	effect := s.RunningPattern
	if effect == "" {
		effect = "IDLE"
	}
	return c.json(c.id(), map[string]any{"state": power, "brightness": s.Brightness, "color_mode": "rgb", "color": map[string]int{"r": s.ColorR, "g": s.ColorG, "b": s.ColorB}, "effect": effect}, true)
}
func (c *Client) catalog() error {
	effects, err := c.patternListFunc()
	if err != nil {
		return err
	}
	err = c.json("bridge/devices", []map[string]any{{"id": c.id(), "topic": c.prefix + "/" + c.id(), "exposes": map[string]any{"state": []string{"ON", "OFF"}, "brightness": []int{1, 100}, "color": map[string]any{"channels": []string{"r", "g", "b"}, "range": []int{0, 255}}, "effect": append(effects, "IDLE")}}}, true)
	if err == nil && c.cfg.MQTT.HADiscoveryEnabled {
		return c.PublishHADiscovery()
	}
	return err
}
func (c *Client) onConnect(client mqtt.Client) {
	generation := c.generation.Add(1)
	for c.generation.Load() == generation && client.IsConnectionOpen() {
		if err := c.initialize(client); err == nil {
			return
		} else {
			log.Printf("[MQTT] initialization failed: %v", err)
		}
		select {
		case <-c.done:
			return
		case <-time.After(time.Second):
		}
	}
}
func (c *Client) initialize(client mqtt.Client) error {
	topics := map[string]byte{}
	for _, s := range []string{c.id() + "/set", c.id() + "/get", "bridge/request/info"} {
		topics[c.prefix+"/"+s] = 1
	}
	if c.cfg.MQTT.HADiscoveryEnabled {
		topics[c.cfg.MQTT.HADiscoveryPrefix+"/status"] = 1
	}
	t := client.SubscribeMultiple(topics, func(_ mqtt.Client, m mqtt.Message) {
		if m.Retained() {
			return
		}
		st := c.state.Clone()
		if m.Topic() == c.prefix+"/"+c.id()+"/set" && !st.IsConnected {
			return
		}
		select {
		case c.inbox <- packet{m.Topic(), string(m.Payload()), st.Session}:
		default:
			log.Print("[MQTT] inbound queue full")
		}
	})
	if err := waitToken(t); err != nil {
		return err
	}
	if err := c.catalog(); err != nil {
		return err
	}
	if err := c.snapshot(); err != nil {
		return err
	}
	if err := c.availability(c.state.Clone().IsConnected); err != nil {
		return err
	}
	return c.Publish("bridge/state", `{"state":"online"}`, true)
}
func (c *Client) decode(body string) (map[string]core.Command, error) {
	var p map[string]any
	bad := fmt.Errorf("invalid MQTT light command")
	if json.Unmarshal([]byte(body), &p) != nil || len(p) == 0 {
		return nil, bad
	}
	out := map[string]core.Command{}
	number := func(v any, min, max int) bool {
		n, ok := v.(float64)
		return ok && n >= float64(min) && n <= float64(max) && n == float64(int(n))
	}
	for k, v := range p {
		var cmd core.Command
		switch k {
		case "state":
			if v != "ON" && (v != "OFF" || len(p) != 1) {
				return nil, bad
			}
			cmd = core.Command{Type: core.CmdSetPower, Payload: map[string]any{"isOn": v == "ON"}}
		case "brightness":
			if !number(v, 1, 100) {
				return nil, bad
			}
			cmd = core.Command{Type: core.CmdSetBrightness, Payload: map[string]any{"value": v}}
		case "color":
			rgb, ok := v.(map[string]any)
			if !ok || len(rgb) != 3 {
				return nil, bad
			}
			for _, key := range []string{"r", "g", "b"} {
				if !number(rgb[key], 0, 255) {
					return nil, bad
				}
			}
			cmd = core.Command{Type: core.CmdSetColor, Payload: rgb}
		case "effect":
			name, ok := v.(string)
			if !ok {
				return nil, bad
			}
			cmd.Type = core.CmdStopPattern
			if name != "IDLE" {
				names, _ := c.patternListFunc()
				if !slices.Contains(names, name) {
					return nil, bad
				}
				cmd = core.Command{Type: core.CmdRunPattern, Payload: map[string]any{"name": name}}
			}
		default:
			return nil, bad
		}
		out[k] = cmd
	}
	return out, nil
}
func (c *Client) worker() {
	pending := map[string]core.Command{}
	var session uint64
	var deadline <-chan time.Time
	send := func(fields map[string]core.Command) {
		st := c.state.Clone()
		if len(fields) == 0 || !st.IsConnected || st.Session != session {
			return
		}
		var steps []core.Command
		for _, k := range []string{"state", "color", "brightness", "effect"} {
			if cmd, ok := fields[k]; ok {
				steps = append(steps, cmd)
			}
		}
		select {
		case c.commandChannel <- core.Command{Type: "mqttLight", Payload: map[string]any{"steps": steps, "session": session}}:
		case <-c.done:
		}
	}
	flush := func() { send(pending); pending = map[string]core.Command{}; deadline = nil }
	for {
		select {
		case <-c.done:
			return
		case <-deadline:
			flush()
		case m := <-c.inbox:
			switch m.topic {
			case c.prefix + "/" + c.id() + "/set":
				if m.session != session {
					flush()
					session = m.session
				}
				fields, err := c.decode(m.body)
				if err != nil {
					log.Print(err)
					continue
				}
				_, power := fields["state"]
				_, effect := fields["effect"]
				if power || effect {
					flush()
					send(fields)
					continue
				}
				for k, v := range fields {
					pending[k] = v
				}
				if deadline == nil {
					deadline = time.After(50 * time.Millisecond)
				}
			case c.cfg.MQTT.HADiscoveryPrefix + "/status":
				if strings.EqualFold(m.body, "online") {
					c.catalog()
					c.snapshot()
				}
			default:
				var req map[string]any
				if json.Unmarshal([]byte(m.body), &req) != nil || req == nil || len(req) > 0 {
					continue
				}
				if m.topic == c.prefix+"/"+c.id()+"/get" {
					c.snapshot()
				} else {
					c.json("bridge/response/info", map[string]any{"version": 1, "state": "online", "device_count": 1}, false)
				}
			}
		}
	}
}
