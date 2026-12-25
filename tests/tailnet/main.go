//go:build testnet

// A pretend tailnet for the emulator tests: a login server, a relay and one
// other computer called desk. Nothing here talks to Tailscale's own servers.
// It is built inside cache/tailscale, where Tailscale's source is.
//
// usage: testnet <folder> <login port> <relay port> <command port> <ssh port>
package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"tailscale.com/derp/derpserver"
	"tailscale.com/ipn"
	"tailscale.com/tailcfg"
	"tailscale.com/tsnet"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/key"
)

func main() {
	dir, login, relay, command, ssh := os.Args[1], os.Args[2], os.Args[3], os.Args[4], os.Args[5]
	quiet := func(string, ...any) {}
	os.Setenv("TS_NO_LOGS_NO_SUPPORT", "true")

	d := derpserver.New(key.NewNode(), quiet)
	l, err := net.Listen("tcp", "127.0.0.1:"+relay)
	if err != nil {
		log.Fatal(err)
	}
	r := httptest.NewUnstartedServer(derpserver.Handler(d)) // it makes itself a certificate
	r.Listener.Close()
	r.Listener = l
	r.Config.TLSNextProto = make(map[string]func(*http.Server, *tls.Conn, http.Handler))
	r.StartTLS()
	port, _ := strconv.Atoi(relay)
	base := "http://127.0.0.1:" + login
	control := &testcontrol.Server{Logf: quiet, ExplicitBaseURL: base, RequireAuth: true, MagicDNSDomain: "tail1a2b3.ts.net", AllOnline: true, AllNodesSameUser: true,
		DERPMap: &tailcfg.DERPMap{OmitDefaultRegions: true, Regions: map[tailcfg.DERPRegionID]*tailcfg.DERPRegion{1: {RegionID: 1, RegionCode: "test", RegionName: "test",
			Nodes: []*tailcfg.DERPNode{{Name: "1a", RegionID: 1, HostName: "127.0.0.1", IPv4: "127.0.0.1", IPv6: "none", DERPPort: port, STUNPort: -1, InsecureForTests: true}}}}}}
	go func() { log.Fatal(http.ListenAndServe("127.0.0.1:"+login, control)) }()

	desk := &tsnet.Server{Dir: filepath.Join(dir, "desk"), Hostname: "desk", ControlURL: base, Logf: quiet, UserLogf: quiet}
	if err := desk.Start(); err != nil {
		log.Fatal(err)
	}
	lc, err := desk.LocalClient()
	if err != nil {
		log.Fatal(err)
	}
	ctx := context.Background()
	for i := 0; ; i++ {
		st, err := lc.Status(ctx)
		if err == nil && st.BackendState == "Running" {
			break
		}
		if err == nil && st.AuthURL != "" {
			control.CompleteAuth(st.AuthURL)
		} else if err == nil && i%20 == 5 {
			_ = lc.StartLoginInteractive(ctx)
		}
		time.Sleep(200 * time.Millisecond)
	}
	l, err = desk.Listen("tcp", ":80")
	if err != nil {
		log.Fatal(err)
	}
	go http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprintf(w, "hello from desk to %s\n", r.RemoteAddr) }))

	board := func() string {
		st, err := lc.Status(ctx)
		if err != nil {
			return ""
		}
		for _, p := range st.Peer {
			if len(p.TailscaleIPs) > 0 {
				return p.TailscaleIPs[0].String()
			}
		}
		return ""
	}
	go func() { // something for this computer's own ssh to connect to
		l, err := net.Listen("tcp", "127.0.0.1:"+ssh)
		if err != nil {
			log.Fatal(err)
		}
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				up, err := desk.Dial(ctx, "tcp", net.JoinHostPort(board(), "22"))
				if err != nil {
					return
				}
				defer up.Close()
				go func() { io.Copy(up, c); up.Close() }()
				io.Copy(c, up)
			}()
		}
	}()

	m := http.NewServeMux()
	m.HandleFunc("GET /approve", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, control.CompleteAuth(r.URL.Query().Get("url")))
	})
	m.HandleFunc("GET /nodes", func(w http.ResponseWriter, r *http.Request) {
		var out []string
		for _, n := range control.AllNodes() {
			out = append(out, fmt.Sprintf("%s %s", n.Name, n.Addresses))
		}
		json.NewEncoder(w).Encode(out)
	})
	m.HandleFunc("GET /fetch", func(w http.ResponseWriter, r *http.Request) { // open the board's page from desk
		c := desk.HTTPClient()
		c.Timeout = 25 * time.Second
		res, err := c.Get("http://" + board() + r.URL.Query().Get("path"))
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		defer res.Body.Close()
		w.WriteHeader(res.StatusCode)
		io.Copy(w, res.Body)
	})
	m.HandleFunc("GET /agree", func(w http.ResponseWriter, r *http.Request) { // to the routes the board offers, like an administrator
		var offers []string
		for _, n := range control.AllNodes() {
			if n.Name == "desk.tail1a2b3.ts.net." || !n.Hostinfo.Valid() {
				continue
			}
			routes := n.Hostinfo.RoutableIPs().AsSlice()
			control.SetSubnetRoutes(n.Key, routes)
			for _, p := range routes {
				offers = append(offers, p.String())
			}
		}
		_, err := lc.EditPrefs(ctx, &ipn.MaskedPrefs{Prefs: ipn.Prefs{RouteAll: true}, RouteAllSet: true})
		json.NewEncoder(w).Encode(map[string]any{"offers": offers, "error": fmt.Sprint(err)})
	})
	m.HandleFunc("GET /through", func(w http.ResponseWriter, r *http.Request) { // open something behind the board
		c := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{DialContext: desk.Dial, DisableKeepAlives: true}}
		res, err := c.Get(r.URL.Query().Get("url"))
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		defer res.Body.Close()
		io.Copy(w, res.Body)
	})
	log.Print("ready")
	log.Fatal(http.ListenAndServe("127.0.0.1:"+command, m))
}
