package mqtt

import (
	"errors"
	"testing"
	"time"

	"bledom-controller/internal/config"
	"bledom-controller/internal/core"
	paho "github.com/eclipse/paho.mqtt.golang"
)

type testToken struct {
	paho.Token
	err error
}

func (testToken) WaitTimeout(time.Duration) bool { return true }
func (t testToken) Error() error                 { return t.err }

type testBroker struct {
	paho.Client
	failure string
	topics  []string
}

func (b *testBroker) IsConnectionOpen() bool { return true }
func (b *testBroker) SubscribeMultiple(map[string]byte, paho.MessageHandler) paho.Token {
	return testToken{}
}
func (b *testBroker) Publish(topic string, qos byte, retain bool, payload any) paho.Token {
	b.topics = append(b.topics, topic)
	if topic == b.failure {
		return testToken{err: errors.New("publish failed")}
	}
	return testToken{}
}
func TestInitializationRequiresEveryPublish(t *testing.T) {
	cfg := new(config.Config)
	cfg.MQTT.DeviceID = "strip"
	cfg.MQTT.ClientID = "agent"
	cfg.MQTT.HADiscoveryEnabled = true
	cfg.MQTT.HADiscoveryPrefix = "ha"
	for _, topic := range []string{"base/bridge/devices", "ha/light/agent/light/config", "base/strip", "base/strip/availability"} {
		b := &testBroker{failure: topic}
		c := Client{client: b, cfg: cfg, prefix: "base", state: core.NewState(), patternListFunc: func() ([]string, error) { return nil, nil }}
		if err := c.initialize(b); err == nil || b.topics[len(b.topics)-1] != topic {
			t.Fatalf("failure at %s: %v %v", topic, b.topics, err)
		}
		b.failure = ""
		if err := c.initialize(b); err != nil || b.topics[len(b.topics)-1] != "base/bridge/state" {
			t.Fatalf("retry: %v %v", b.topics, err)
		}
	}
}
func TestWorkerDropsPreviousSession(t *testing.T) {
	cfg := new(config.Config)
	cfg.MQTT.DeviceID = "strip"
	c := Client{cfg: cfg, state: core.NewState(), inbox: make(chan packet, 3), done: make(chan struct{}), commandChannel: make(core.CommandChannel, 3)}
	c.state.SetConnection(true, 0)
	old := c.state.Clone().Session
	c.state.SetConnection(false, 0)
	c.state.SetConnection(true, 0)
	current := c.state.Clone().Session
	c.inbox <- packet{"/strip/set", `{"brightness":31}`, old}
	c.inbox <- packet{"/strip/set", `{"state":"OFF"}`, current}
	go c.worker()
	defer close(c.done)
	select {
	case cmd := <-c.commandChannel:
		if cmd.Payload["session"] != current || cmd.Payload["steps"].([]core.Command)[0].Type != core.CmdSetPower {
			t.Fatal(cmd)
		}
	case <-time.After(time.Second):
		t.Fatal("current command missing")
	}
}
