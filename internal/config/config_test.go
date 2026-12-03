package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadRejectsInvalidDuration(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	for _, field := range []string{"scan_timeout", "connect_timeout", "heartbeat_interval", "retry_delay"} {
		for _, value := range []string{"invalid", "0s", "-1ms"} {
			if err := os.WriteFile(p, []byte(fmt.Sprintf(`{"ble":{"%s":"%s"}}`, field, value)), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "ble."+field) {
				t.Fatalf("%s %s: %v", field, value, err)
			}
		}
	}
}
