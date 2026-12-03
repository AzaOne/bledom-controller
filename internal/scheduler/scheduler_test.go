package scheduler

import (
	"bledom-controller/internal/core"
	"os"
	"path/filepath"
	"testing"
)

func TestSchedulePersistence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "schedules.json")
	if err := os.WriteFile(path, []byte(`{"4":{"spec":"* * * * *","command":"power on"},"7":{"spec":"* * * * *","command":"lua old()"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	s := NewScheduler(nil, path)
	if s.GetAll()[7].Enabled || !s.GetAll()[4].Enabled {
		t.Fatal("legacy entries")
	}
	if err := s.Update(4, "* * * * *", "lua invalid()"); err == nil {
		t.Fatal("accepted inline Lua")
	}
	if err := s.Add("* * * * *", "power typo"); err == nil {
		t.Fatal("accepted invalid power")
	}
	if err := s.Update(4, "* * * * *", "pattern morning light.lua"); err != nil {
		t.Fatal(err)
	}
	s = NewScheduler(nil, path)
	cmd, err := s.RunNow(4)
	if err != nil || cmd.Type != core.CmdRunPattern || cmd.Payload["name"] != "morning light.lua" {
		t.Fatal(cmd, err)
	}
	notifications := 0
	s.SetOnChange(func() { notifications++ })
	s.schedulesFile = dir // Rename over this directory must fail, even as root.
	if err := s.Remove(4); err == nil {
		t.Fatal("save unexpectedly succeeded")
	}
	if notifications != 0 || s.GetAll()[4].Command != "pattern morning light.lua" {
		t.Fatal("published failed mutation")
	}
}
