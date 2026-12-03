package agent

import (
	"bledom-controller/internal/ble"
	"bledom-controller/internal/core"
	"bledom-controller/internal/lua"

	"testing"
	"time"
)

func TestCompoundLightUpdate(t *testing.T) {

	a := Agent{state: core.NewState(), eventBus: core.NewEventBus()}
	a.bleController = ble.NewController(a.eventBus, nil, time.Second, time.Second, time.Second, time.Second, 10, 1)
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

func TestPatternLoadRepliesToRequester(t *testing.T) {
	dir := t.TempDir()
	a := Agent{state: core.NewState(), luaEngine: lua.NewEngine(nil, dir, nil)}
	if err := a.luaEngine.SavePatternCode("test.lua", "return 42"); err != nil {
		t.Fatal(err)
	}
	var got string
	cmd := core.Command{Type: core.CmdGetPatternCode, Payload: map[string]any{"name": "test.lua"}, Reply: func(kind string, payload any) {
		if kind != "pattern_code" {
			t.Fatal(kind)
		}
		got = payload.(map[string]string)["code"]
	}}
	a.handleCommand(cmd)
	if got != "return 42" {
		t.Fatal("missing private response")
	}
}
