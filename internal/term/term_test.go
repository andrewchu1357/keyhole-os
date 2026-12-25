package term

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"keyhole/internal/ws"
)

type client struct {
	t *testing.T
	c *websocket.Conn
	s string
}

func (c *client) until(want string) {
	c.t.Helper()
	c.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	for !strings.Contains(c.s, want) {
		var m []byte
		if err := websocket.Message.Receive(c.c, &m); err != nil {
			c.t.Fatalf("waiting for %q: %v; got %q", want, err, c.s)
		}
		c.s += string(m)
	}
}
func (c *client) say(s string) { websocket.Message.Send(c.c, []byte(s)) }

func TestQueries(t *testing.T) {
	in := "a\x1b[6nb\x1b[31mred\x1b[0m\x1b[cc\x1b[>0cd\x1b]11;?\x07e\x1b[2Jf\x1b]0;title\x07"
	if got := string(queries.ReplaceAll([]byte(in), nil)); got != "ab\x1b[31mred\x1b[0mcde\x1b[2Jf\x1b]0;title\x07" {
		t.Errorf("%q", got)
	}
}

func TestComeBack(t *testing.T) {
	set := &Set{Dir: t.TempDir(), Env: func() []string { return []string{"PATH=/usr/bin:/bin", "PS1=ready> ", "ENV="} }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := ws.Upgrade(w, r)
		if err != nil {
			return
		}
		id, _ := strconv.Atoi(r.URL.Query().Get("id"))
		set.Serve(c, id)
	}))
	defer srv.Close()
	dial := func(id string) *client {
		c, err := websocket.Dial("ws"+srv.URL[4:]+"/?id="+id, "", srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		websocket.Message.Send(c, `{"rows":30,"cols":99}`)
		return &client{t: t, c: c}
	}
	a := dial("")
	a.until(`{"id":1}`)
	a.say("(sleep 1; echo late-$((40+2))) & stty size\n")
	a.until("30 99")
	a.c.Close()
	time.Sleep(1500 * time.Millisecond)
	if l := set.List(); len(l) != 1 || l[0].Open {
		t.Fatalf("%+v", l)
	}
	b := dial("1")
	b.until("late-42") // printed while nobody was looking
	c := dial("1")
	c.until("late-42")
	b.until("somewhere else")
	c.say("sleep 55\n")
	time.Sleep(400 * time.Millisecond)
	if l := set.List(); l[0].Doing != "sleep" || !l[0].Open {
		t.Errorf("%+v", l)
	}
	for i := 0; i < 3; i++ {
		dial("").until(`"id"`)
	}
	d := dial("")
	d.until("Close one first")
	set.Close(1)
	c.until("The session ended")
	time.Sleep(100 * time.Millisecond)
	if len(set.List()) != 3 {
		t.Error(set.List())
	}
	e := dial("2")
	e.until("$ ")
	e.say("sleep 50 & exit\n") // a background job must not keep it hanging
	e.until("The session ended")
	f := dial("1")
	f.until("has ended")
	set.LetGo()
	if l := set.List(); len(l) != 2 || l[0].Open {
		t.Errorf("%+v", l)
	}
	set.Close(3)
	set.Close(4)
}
