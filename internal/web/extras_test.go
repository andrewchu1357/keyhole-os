package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"keyhole/internal/config"
	"keyhole/internal/sensors"
)

const goodKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIJdD7y3aLq454yWBdwLWbieU1ebz9/cu7/QEXn9OIeZJ me@desk"

func TestSSHPage(t *testing.T) {
	r := newRig(t)
	c := cookie(r.claim())
	if w := r.do("POST", "/api/ssh", `{"on":true}`, c); w.Code != 400 {
		t.Error("switched on without a key:", w.Code)
	}
	if w := r.do("POST", "/api/ssh/add", `{"key":"-----BEGIN OPENSSH PRIVATE KEY-----"}`, c); w.Code != 400 {
		t.Error("took a private key:", w.Code)
	}
	body, _ := json.Marshal(map[string]string{"key": goodKey})
	if w := r.do("POST", "/api/ssh/add", string(body), c); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if w := r.do("POST", "/api/ssh/add", string(body), c); w.Code != 400 {
		t.Error("same key twice:", w.Code)
	}
	var got struct {
		On   bool
		Keys []struct{ Name, Print string }
	}
	json.Unmarshal(r.do("GET", "/api/ssh", "", c).Body.Bytes(), &got)
	if !got.On || len(got.Keys) != 1 || got.Keys[0].Name != "me@desk" || !strings.HasPrefix(got.Keys[0].Print, "SHA256:") {
		t.Errorf("%+v", got)
	}
	body, _ = json.Marshal(map[string]string{"print": got.Keys[0].Print})
	r.do("POST", "/api/ssh/remove", string(body), c)
	if x := r.s.Store.Get(); x.SSH || len(x.SSHKeys) != 0 {
		t.Error("without keys it has to go off")
	}
}

func TestSensorsPage(t *testing.T) {
	r := newRig(t)
	c := cookie(r.claim())
	r.do("POST", "/api/pins/4", `{"mode":"out"}`, c)
	if w := r.do("POST", "/api/sensors", `{"oneWire":true}`, c); w.Code != 400 || !strings.Contains(w.Body.String(), "GPIO 4") {
		t.Error("took a pin that was in use:", w.Code, w.Body)
	}
	if w := r.do("POST", "/api/sensors", `{"i2c":true,"probes":[{"pin":17,"kind":"dht22"},{"pin":17,"kind":"dht11"}]}`, c); w.Code != 400 {
		t.Error("two on one pin:", w.Code)
	}
	if w := r.do("POST", "/api/sensors", `{"i2c":true,"probes":[{"pin":3,"kind":"dht22"}]}`, c); w.Code != 400 {
		t.Error("shared the bus's pin:", w.Code)
	}
	if w := r.do("POST", "/api/sensors", `{"i2c":true,"probes":[{"pin":17,"kind":"dht22"}]}`, c); w.Code != 200 {
		t.Error(w.Code, w.Body)
	}
	if err := r.s.Sensors.Add(sensors.Reading{ID: "log-tank", Name: "Tank", Unit: "%", Value: 71.5}); err != nil {
		t.Fatal(err)
	}
	if w := r.do("POST", "/api/readings/log-tank", `{"name":"Rain barrel"}`, c); w.Code != 200 {
		t.Error(w.Code, w.Body)
	}
	if b := r.do("GET", "/api/sensors", "", c).Body.String(); !strings.Contains(b, "Rain barrel") || !strings.Contains(b, "71.5") {
		t.Error(b)
	}
	if w := r.do("GET", "/api/readings/log-tank", "", c); w.Code != 200 || !strings.Contains(w.Body.String(), "71.5") {
		t.Error(w.Code, len(w.Body.String()))
	}
	w := r.do("GET", "/api/readings/log-tank/file", "", c)
	if !strings.Contains(w.Header().Get("Content-Disposition"), "rain-barrel.csv") || !strings.Contains(w.Body.String(), ",71.5,71.5,71.5") {
		t.Error(w.Header(), w.Body)
	}
	if w := r.do("GET", "/api/readings/nope", "", c); w.Code != 404 {
		t.Error(w.Code)
	}
	r.do("DELETE", "/api/readings/log-tank", "", c)
	if b := r.do("GET", "/api/sensors", "", c).Body.String(); strings.Contains(b, "Rain barrel") || len(r.s.Store.Get().Sensors.Names) != 0 {
		t.Error("not forgotten")
	}
}

func TestMQTTPassword(t *testing.T) {
	r := newRig(t)
	c := cookie(r.claim())
	if w := r.do("POST", "/api/sensors/mqtt", `{"on":true,"host":"192.168.1.20","user":"pi","password":"hush-hush"}`, c); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if b := r.do("GET", "/api/sensors", "", c).Body.String(); strings.Contains(b, "hush") || !strings.Contains(b, `"hasPassword":true`) {
		t.Error("the password came back:", b)
	}
	r.do("POST", "/api/sensors/mqtt", `{"on":true,"host":"192.168.1.21","user":"pi"}`, c)
	if x := r.s.Store.Get().MQTT; x.Password != "hush-hush" || x.Host != "192.168.1.21" {
		t.Errorf("%+v", x)
	}
	if w := r.do("POST", "/api/sensors/mqtt", `{"on":true,"host":"not a host"}`, c); w.Code != 400 {
		t.Error(w.Code)
	}
}

func TestTailnetSettings(t *testing.T) {
	r := newRig(t)
	w := r.do("POST", "/api/setup", strings.Replace(claim, "}", `,"tailnet":{"authKey":" tskey-auth-abc "}}`, 1))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	c := cookie(session(w))
	if x := r.s.Store.Get().Tailnet; !x.On || x.AuthKey != "tskey-auth-abc" {
		t.Errorf("%+v", x)
	}
	// The key is worth as much as a password until it has been used.
	for _, p := range []string{"/api/tailnet", "/api/status", "/api/system/backup"} {
		if b := r.do("GET", p, "", c).Body.String(); strings.Contains(b, "tskey") {
			t.Error(p, "gives the key away")
		}
	}
	if w := r.do("POST", "/api/tailnet", `{"server":"ftp://nope"}`, c); w.Code != 400 {
		t.Error(w.Code)
	}
	r.do("POST", "/api/tailnet/leave", "{}", c)
	if f := r.s.Tailnet.(*fakeTail); f.left.Load() != 1 || r.s.Store.Get().Tailnet.On {
		t.Error("didn't leave")
	}
}

func TestApps(t *testing.T) {
	r := newRig(t)
	c := cookie(r.claim())
	if w := r.do("POST", "/api/apps/nope", `{"on":true}`, c); w.Code != 400 {
		t.Error(w.Code)
	}
	if w := r.do("POST", "/api/apps/broker", `{"on":true,"settings":{"user":"pi","password":"hush-hush"}}`, c); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	b := r.do("GET", "/api/apps", "", c).Body.String()
	if strings.Contains(b, "hush") || !strings.Contains(b, `"set":{"bridge_password`) && !strings.Contains(b, `"password":true`) {
		t.Error(b)
	}
	r.do("POST", "/api/apps/broker", `{"on":false,"settings":{"user":"pi2","password":""}}`, c)
	if a := r.s.Store.Get().Apps["broker"]; a.On || a.Settings["user"] != "pi2" || a.Settings["password"] != "hush-hush" {
		t.Errorf("%+v", a)
	}
	if w := r.do("POST", "/api/apps/broker", `{"on":true,"settings":{"bridge":"a b"}}`, c); w.Code != 400 {
		t.Error(w.Code)
	}
	if w := r.do("DELETE", "/api/apps/broker", "", c); w.Code != 200 || len(r.s.Store.Get().Apps) != 0 {
		t.Error(w.Code, w.Body)
	}
	if w := r.do("DELETE", "/api/apps/..", "", c); w.Code == 200 {
		t.Error("wiped a folder that isn't an app's")
	}
}

func TestBlockingSettings(t *testing.T) {
	r := newRig(t)
	c := cookie(r.claim())
	if w := r.do("POST", "/api/network/blocking", `{"on":true,"block":["https://Games.Example/play"," "],"allow":["ok.example"]}`, c); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if x := r.s.Store.Get(); strings.Join(x.BlockNames, ",") != "games.example" || strings.Join(x.AllowNames, ",") != "ok.example" {
		t.Error(x.BlockNames, x.AllowNames)
	}
	if !r.s.Blocker.Blocked("www.games.example") || r.s.Blocker.Blocked("ok.example") {
		t.Error("not in force")
	}
}

func TestRestoreExtras(t *testing.T) {
	r := newRig(t)
	r.claim()
	x := r.s.Store.Get()
	x.SSH, x.SSHKeys = true, []config.SSHKey{{Name: "desk", Key: goodKey}}
	x.Apps = map[string]config.App{"broker": {On: true, Settings: map[string]string{"user": "pi"}}, "gone": {On: true}}
	x.Sensors = config.Sensors{I2C: true, Probes: []config.Probe{{Pin: 3, Kind: "dht22"}, {Pin: 17, Kind: "dht22"}}}
	x.Pins = map[int]config.Pin{2: {Mode: "out"}, 17: {Mode: "out"}, 22: {Mode: "out"}}
	if err := r.s.checkExtras(&x); err != nil {
		t.Fatal(err)
	}
	if !x.SSH || len(x.Apps) != 1 || len(x.Sensors.Probes) != 1 || len(x.Pins) != 1 {
		t.Errorf("%+v", x)
	}
	x.SSHKeys[0].Key = `command="sh" ` + goodKey
	if r.s.checkExtras(&x) == nil {
		t.Error("took a key with extras in front")
	}
}

func TestNotifyAndWake(t *testing.T) {
	r := newRig(t)
	c := cookie(r.claim())
	got := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		b, _ := io.ReadAll(q.Body)
		got <- q.Header.Get("Title") + ": " + string(b)
	}))
	defer srv.Close()
	want := func(code int, method, path, body string) string {
		t.Helper()
		w := r.do(method, path, body, c)
		if w.Code != code {
			t.Errorf("%s %s %s: %d %s", method, path, body, w.Code, w.Body)
		}
		return w.Body.String()
	}
	want(400, "POST", "/api/notify/test", `{}`)
	want(400, "POST", "/api/notify", `{"url":"my-topic"}`)
	want(400, "POST", "/api/notify", `{"url":"file:///etc/passwd"}`)
	want(200, "POST", "/api/notify", `{"url":" `+srv.URL+`/topic ","board":true}`)
	want(200, "POST", "/api/notify/test", `{}`)
	if m := <-got; !strings.Contains(m, "test") {
		t.Error(m)
	}
	if b := want(200, "GET", "/api/notify", ""); !strings.Contains(b, `"board":true`) || !strings.Contains(b, `"programs":false`) {
		t.Error(b)
	}
	srv.Close()
	if b := want(400, "POST", "/api/notify/test", `{}`); strings.Contains(b, "topic") {
		t.Error("the address is repeated in an error:", b)
	}

	want(400, "POST", "/api/machines", `{"name":"Desk","mac":"hello"}`)
	want(400, "POST", "/api/machines", `{"name":"","mac":"3c:52:82:aa:bb:cc"}`)
	want(400, "POST", "/api/machines", `{"name":"Everyone","mac":"ff:ff:ff:ff:ff:ff"}`)
	want(200, "POST", "/api/machines", `{"name":" Desk ","mac":"3C-52-82-AA-BB-CC"}`)
	want(400, "POST", "/api/machines", `{"name":"desk","mac":"3c:52:82:aa:bb:cd"}`)
	if b := want(200, "GET", "/api/machines", ""); !strings.Contains(b, `{"name":"Desk","mac":"3c:52:82:aa:bb:cc"}`) {
		t.Error(b)
	}
	woken = nil
	want(400, "POST", "/api/machines/wake", `{"name":"Lamp"}`)
	want(200, "POST", "/api/machines/wake", `{"name":"Desk"}`)
	if len(woken) != 1 || woken[0] != "3c:52:82:aa:bb:cc" {
		t.Error(woken)
	}
	want(400, "POST", "/api/devices", `{"mac":"phone","name":"Mine"}`)
	want(400, "POST", "/api/devices", `{"mac":"5E:22:10:AA:01:9F","name":"Mine"}`)
	want(200, "POST", "/api/devices", `{"mac":"5e:22:10:aa:01:9f","name":" Mine "}`)
	if d := r.s.Store.Get().Devices; d["5e:22:10:aa:01:9f"] != "Mine" {
		t.Error(d)
	}
	want(200, "POST", "/api/devices", `{"mac":"5e:22:10:aa:01:9f","name":""}`)
	if d := r.s.Store.Get().Devices; len(d) != 0 {
		t.Error(d)
	}
	want(200, "POST", "/api/machines/remove", `{"name":"Desk"}`)
	if b := want(200, "GET", "/api/machines", ""); !strings.Contains(b, `"items":[]`) {
		t.Error(b)
	}
}
