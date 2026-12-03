package ble

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/time/rate"
)

func TestSessionRetryPreservesBarriers(t *testing.T) {
	s := newWriteSession(3)
	enqueue := func(kind frameKind, value byte) { s.enqueue(pendingWrite{kind, []byte{value}}) }
	enqueue(colorFrame, 1)
	busy := dbus.Error{Name: "org.bluez.Error.InProgress", Body: []any{"operation pending"}}
	lost := dbus.Error{Name: "org.bluez.Error.NotConnected"}
	var sent []byte
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := s.run(ctx, rate.NewLimiter(rate.Inf, 1), func(p []byte) (int, error) {
		sent = append(sent, p[0])
		switch len(sent) {
		case 1:
			enqueue(colorFrame, 2)
			enqueue(brightnessFrame, 3)
			enqueue(colorFrame, 4)
			enqueue(orderedCommand, 5)
			enqueue(colorFrame, 6)
			enqueue(brightnessFrame, 7)
			enqueue(colorFrame, 8)
			enqueue(brightnessFrame, 9)
			return 0, busy
		case 2:
			return 0, &busy
		case 6:
			return 0, lost
		}
		return len(p), nil
	})
	var e dbus.Error
	if !errors.As(err, &e) || e.Name != lost.Name || !slices.Equal(sent, []byte{1, 4, 3, 5, 8, 9}) {
		t.Fatalf("sent %v, error %v", sent, err)
	}
}
