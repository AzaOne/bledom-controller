package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"bledom-controller/internal/core"
	"bledom-controller/internal/lua"
	"github.com/gorilla/websocket"
)

func TestEditorAccessAndPrivateReply(t *testing.T) {
	cmds := make(core.CommandChannel, 4)
	s, err := NewServer(lua.NewEngine(nil, t.TempDir(), nil), nil, nil, nil, cmds, "0", "", nil, false, "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	h := httptest.NewServer(s.httpServer.Handler)
	defer h.Close()
	addr := "ws" + strings.TrimPrefix(h.URL, "http") + "/ws"
	dial := func(origin string) (*websocket.Conn, *http.Response, error) {
		return websocket.DefaultDialer.Dial(addr, http.Header{"Origin": []string{origin}})
	}
	if c, r, err := dial("https://unrelated.example"); err == nil {
		c.Close()
		t.Fatal("accepted cross-origin request")
	} else if r == nil || r.StatusCode != 403 {
		t.Fatalf("unexpected handshake response: %v", err)
	}
	read := func(c *websocket.Conn, kind string) Message {
		t.Helper()
		c.SetReadDeadline(time.Now().Add(2 * time.Second))
		var m Message
		if err := c.ReadJSON(&m); err != nil || m.Type != kind {
			t.Fatalf("want %s, got %v (%v)", kind, m, err)
		}
		return m
	}
	connect := func() *websocket.Conn {
		t.Helper()
		c, _, err := dial(h.URL)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		read(c, "pattern_list")
		read(c, "editor_access")
		return c
	}
	owner, other := connect(), connect()
	send := func(c *websocket.Conn, cmd incomingCommand) {
		t.Helper()
		if err := c.WriteJSON(cmd); err != nil {
			t.Fatal(err)
		}
	}
	send(owner, incomingCommand{Type: "unlockEditor", Token: "wrong"})
	read(owner, "editor_access")
	read(owner, "command_error")
	send(owner, incomingCommand{Type: "unlockEditor", Token: "test-secret"})
	read(owner, "editor_access")
	send(owner, incomingCommand{Type: string(core.CmdGetPatternCode)})
	select {
	case cmd := <-cmds:
		cmd.Reply("pattern_code", "private text")
	case <-time.After(2 * time.Second):
		t.Fatal("missing authorized command")
	}
	read(owner, "pattern_code")
	for _, kind := range []core.CommandType{core.CmdGetPatternCode, core.CmdSavePatternCode, core.CmdDeletePattern} {
		send(other, incomingCommand{Type: string(kind)})
		read(other, "command_error") // A leaked pattern_code would arrive before this reply.
	}
	if len(cmds) != 0 {
		t.Fatal("locked command reached the agent")
	}
}
