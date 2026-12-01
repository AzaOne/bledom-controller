package mqtt

import "testing"

func TestDecodeLight(t *testing.T) {
	c := Client{patternListFunc: func() ([]string, error) { return []string{"sunrise.lua"}, nil }}
	for _, body := range []string{`{"brightness":1,"color":{"r":0,"g":100,"b":255}}`, `{"effect":"sunrise.lua","state":"ON"}`, `{"effect":"IDLE"}`, `{"state":"OFF"}`} {
		if _, err := c.decode(body); err != nil {
			t.Errorf("%s: %v", body, err)
		}
	}
	for _, body := range []string{`{}`, `null`, `{"brightness":0}`, `{"brightness":100.5}`, `{"state":"OFF","brightness":50}`, `{"color":{"r":0,"g":255}}`, `{"state":"ON","effect":"missing"}`, `{"unknown":1}`} {
		if _, err := c.decode(body); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}
