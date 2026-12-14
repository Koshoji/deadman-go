package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"runtime"
	"strings"
)

type spec struct {
	name, addr, source, tcp, url string
	relay, via, system, netns    string
	user, key, community         string
	method, username, password   string
	keep, insecure, remote, ipv6 bool
}

func (s spec) address() string {
	if s.url != "" {
		return s.url
	}
	return s.addr
}

type target struct {
	spec
	stats
	transport *http.Transport
	connected bool
}

type stats struct {
	up              bool
	sent, lost      int
	rtt, total, avg float64
	history         []rune
}

type result struct {
	ok        bool
	ms        float64
	reconnect bool
}

func (s *stats) record(r result, scale, width int) {
	s.sent++
	s.up = r.ok
	c := 'X'
	if r.ok {
		s.rtt = r.ms
		s.total += r.ms
		s.avg = s.total / float64(s.sent)
		c = '█'
		for i := 1; i <= 7; i++ {
			if r.ms < float64(scale*i) {
				c = '▁' + rune(i-1)
				break
			}
		}
		if r.reconnect {
			c = 'C'
		}
	} else {
		s.lost++
	}
	s.history = append(s.history, 0)
	copy(s.history[1:], s.history)
	s.history[0] = c
	s.history = s.history[:min(width, len(s.history))]
}

func parse(line string) (spec, error) {
	f := strings.Fields(line)
	var s spec
	if len(f) == 0 || strings.Trim(f[0], "-") == "" {
		return s, nil
	}
	if len(f) < 2 {
		return s, fmt.Errorf("missing address")
	}
	s.name, s.addr = f[0], f[1]
	s.system = map[string]string{"linux": "Linux", "darwin": "Darwin", "freebsd": "FreeBSD"}[runtime.GOOS]
	s.method = "https"
	for _, pair := range f[2:] {
		k, v, ok := strings.Cut(pair, "=")
		if !ok {
			return s, fmt.Errorf("expected key=value")
		}
		switch k {
		case "source":
			s.source = v
		case "tcp":
			s.tcp = v
		case "http":
			s.url = v
		case "keepalive":
			switch strings.ToLower(v) {
			case "yes", "true", "on", "1":
				s.keep = true
			}
		default:
			switch k {
			case "relay":
				s.relay = v
			case "os":
				s.system = v
			case "via":
				s.via = v
			case "user":
				s.user = v
			case "key":
				s.key = v
			case "community":
				s.community = v
			case "netns":
				s.netns = v
			case "method":
				s.method = v
			case "username":
				s.username = v
			case "password":
				s.password = v
			case "verify":
				s.insecure = !strings.EqualFold(v, "true")
			default:
				continue
			}
			s.remote = true
		}
	}
	if s.url != "" && s.keep {
		u, err := url.Parse(s.url)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return s, fmt.Errorf("invalid HTTP URL")
		}
		if s.source != "" && net.ParseIP(s.source) == nil {
			return s, fmt.Errorf("source must be an IP address with keepalive=yes")
		}
	}
	if ip, err := netip.ParseAddr(s.addr); err == nil {
		s.ipv6 = ip.Is6()
	} else {
		ips, err := net.LookupIP(s.addr)
		if err != nil || len(ips) == 0 {
			return s, fmt.Errorf("invalid IP address %q", s.addr)
		}
		s.ipv6 = ips[0].To4() == nil
	}
	if s.tcp == "" && s.url == "" && s.remote {
		if s.relay == "" {
			return s, fmt.Errorf("missing relay")
		}
		switch s.via {
		case "snmp":
			if s.community == "" {
				return s, fmt.Errorf("missing community")
			}
		case "routeros_api":
			if s.username == "" || s.password == "" {
				return s, fmt.Errorf("missing username or password")
			}
		case "", "vrf", "netns":
		default:
			return s, fmt.Errorf("unknown relay type %q", s.via)
		}
	}
	return s, nil
}

func readConfig(path string) ([]spec, error) {
	var r io.Reader = os.Stdin
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		r = f
	}
	var rows []spec
	scan := bufio.NewScanner(r)
	for i := 1; scan.Scan(); i++ {
		line := strings.TrimSpace(scan.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		s, err := parse(line)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, i, err)
		}
		rows = append(rows, s)
	}
	return rows, scan.Err()
}

// Reuse each matching row once, including its HTTP connection pool.
func reconcile(old []*target, rows []spec) []*target {
	pools := map[spec][]*target{}
	for _, t := range old {
		if t != nil {
			pools[t.spec] = append(pools[t.spec], t)
		}
	}
	next := make([]*target, len(rows))
	for i, s := range rows {
		if s.name == "" {
			continue
		}
		if p := pools[s]; len(p) > 0 {
			next[i] = p[0]
			pools[s] = p[1:]
		} else {
			next[i] = &target{spec: s}
		}
	}
	for _, p := range pools {
		for _, t := range p {
			if t.transport != nil {
				t.transport.CloseIdleConnections()
			}
		}
	}
	return next
}
