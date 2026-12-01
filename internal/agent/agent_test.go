package agent

import (
	"bledom-controller/internal/ble"
	"bledom-controller/internal/core"
	"context"
	"testing"
	"time"
)

func TestCompoundLightUpdate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := Agent{state: core.NewState(), eventBus: core.NewEventBus()}
	a.bleController = ble.NewController(ctx, a.eventBus, nil, time.Second, time.Second, time.Second, time.Second, 10, 1)
	a.state.SetConnection(true, 0)
	session := a.state.Clone().Session
	events := a.eventBus.Subscribe(core.PowerChangedEvent, core.StateChangedEvent, core.LightUpdateCompleted)
	cmd := core.Command{Type: "mqttLight", Payload: map[string]any{"session": session, "steps": []core.Command{{Type: core.CmdSetPower, Payload: map[string]any{"isOn": true}}, {Type: core.CmdSetBrightness, Payload: map[string]any{"value": float64(65)}}}}}
	a.handleCommand(cmd)
	if len(events) != 3 {
		t.Fatal("unexpected event count", len(events))
	}
	if !(<-events).Intermediate || !(<-events).Intermediate || (<-events).Type != core.LightUpdateCompleted {
		t.Fatal("expected one final MQTT update")
	}
	if a.state.LightSnapshot().Brightness != 65 {
		t.Fatal("incorrect final brightness")
	}
	a.state.SetConnection(false, 0)
	a.state.SetConnection(true, 0)
	a.handleCommand(cmd)
	if len(events) != 0 {
		t.Fatal("stale command executed")
	}
}
