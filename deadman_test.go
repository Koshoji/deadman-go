package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gdamore/tcell/v2"
)

func TestHistory(t *testing.T) {
	var s stats
	for i := 0; i < 8; i++ {
		s.record(result{ok: true, ms: float64(i * 10)}, 10, 8)
	}
	if string(s.history) != "█▇▆▅▄▃▂▁" {
		t.Fatal(string(s.history))
	}
	s.record(result{}, 10, 8)
	if s.avg != 35 || s.rtt != 70 || s.lost != 1 {
		t.Fatal(s)
	}
	s.record(result{ok: true, ms: 20, reconnect: true}, 10, 8)
	if string(s.history) != "CX█▇▆▅▄▃" || s.avg != 30 {
		t.Fatal(s)
	}
}

func TestReload(t *testing.T) {
	f := filepath.Join(t.TempDir(), "test.conf")
	load := func(content string) []spec {
		if err := os.WriteFile(f, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		rows, err := readConfig(f)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	old := reconcile(nil, load("# comment\na 127.0.0.1\n---\nb ::1\n"))
	old[0].record(result{}, 10, 10)
	rows := reconcile(old, load("b ::1\n---\na 127.0.0.1\na 127.0.0.1\n"))
	if rows[0] != old[2] || rows[1] != nil || rows[2].lost != 1 || rows[3].lost != 0 {
		t.Fatal(rows)
	}
	if _, err := parse("a 127.0.0.1 http=http://localhost/ keepalive=on source=en0"); err == nil {
		t.Fatal("accepted interface")
	}
}

func TestScreen(t *testing.T) {
	sc := tcell.NewSimulationScreen("UTF-8")
	if err := sc.Init(); err != nil {
		t.Fatal(err)
	}
	defer sc.Fini()
	sc.SetSize(100, 16)
	a := &target{spec: spec{name: "local", addr: "127.0.0.1"}}
	a.record(result{}, 7, 50)
	a.record(result{ok: true, ms: 21.3}, 7, 50)
	draw(sc, []*target{a, nil}, "From: host", 7, 1, -2)
	line := func(y int) string {
		var s strings.Builder
		for x := 0; x < 100; x++ {
			r, _, _, _ := sc.GetContent(x, y)
			s.WriteRune(r)
		}
		return strings.TrimRight(s.String(), " ")
	}
	if line(5) != " > local     127.0.0.1        50%   21   10    2  ▄X" || line(6) != "   "+strings.Repeat("-", 94) {
		t.Fatalf("%q %q", line(5), line(6))
	}
	for x, color := range map[int]tcell.Color{50: tcell.ColorGreen, 51: tcell.ColorMaroon} {
		_, _, style, _ := sc.GetContent(x, 5)
		fg, _, _ := style.Decompose()
		if fg != color {
			t.Errorf("column %d: %v", x, fg)
		}
	}
}

func TestHTTP(t *testing.T) {
	var n atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 2 {
			w.Header().Set("Connection", "close")
		}
		if r.URL.RequestURI() != "/path?q=1" {
			t.Error(r.URL)
		}
		w.WriteHeader(503)
		fmt.Fprint(w, "body")
	}))
	defer server.Close()
	a := target{spec: spec{url: server.URL + "/path?q=1", keep: true, source: "127.0.0.1"}}
	for i := 0; i < 3; i++ {
		r := a.probe(context.Background())
		if !r.ok || r.reconnect != (i == 2) {
			t.Fatalf("%d: %+v", i, r)
		}
	}
	if _, err := exec.LookPath("curl"); err == nil {
		a.keep = false
		if !a.probe(context.Background()).ok {
			t.Error("curl 503")
		}
	}
}

func TestRouter(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, _ := r.BasicAuth()
		if r.Method != "POST" || r.URL.Path != "/rest/ping" || u != "user" || p != "pass" {
			t.Error("request")
		}
		fmt.Fprint(w, `[{"packet-loss":"0","min-rtt":"12ms340us","ttl":"64"}]`)
	}))
	defer server.Close()
	a := target{spec: spec{addr: "127.0.0.1", via: "routeros_api", relay: strings.TrimPrefix(server.URL, "https://"), method: "https", insecure: true, username: "user", password: "pass"}}
	if r := a.probe(context.Background()); !r.ok || r.ms != 12.34 {
		t.Fatal(r)
	}
}

func TestCommands(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	for _, c := range []struct {
		line, cmd, args, out string
		ms                   float64
	}{
		{"a 127.0.0.1 relay=test via=netns os=Linux source=eth0", "ip", "netns exec test ping -c 1 -I eth0 127.0.0.1", "ttl=64 time=1.2", 1.2},
		{"a 127.0.0.1 relay=test via=vrf", "ip", "vrf exec test ping -c 1 127.0.0.1", "time=8", 8},
		{"a 127.0.0.1 relay=test user=foo key=test.key", "ssh", "-o ConnectTimeout=3 -o StrictHostKeyChecking=no -i test.key -l foo -- test 'ping' '-c' '1' '127.0.0.1'", "time=3.1", 3.1},
		{"a 127.0.0.1 tcp=dstport:80", "hping3", "-S 127.0.0.1 -p 80 -c 1", "round-trip min/avg/max = 4.5", 4},
		{"a 127.0.0.1 via=snmp relay=test community=public", "snmpping", "-Cc1 -v 2c -c public test 127.0.0.1", "rtt min/avg/max/stddev = 5", 5},
		{"a ::1", "ping6", "-c 1 ::1", "hlim=64 time=0.2", 0.2},
	} {
		script := fmt.Sprintf("#!/bin/sh\n[ \"$*\" = %q ] && echo %q\n", c.args, c.out)
		if err := os.WriteFile(filepath.Join(dir, c.cmd), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		s, err := parse(c.line)
		if err != nil {
			t.Fatal(err)
		}
		a := target{spec: s}
		if r := a.probe(context.Background()); !r.ok || r.ms != c.ms {
			t.Errorf("%s %+v", c.cmd, r)
		}
	}
}
