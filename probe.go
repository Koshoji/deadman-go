package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	icmpTime   = regexp.MustCompile(`time=(\d+(?:\.\d+)?)`)
	tcpTime    = regexp.MustCompile(`round-trip min/avg/max = (\d+)`)
	snmpTime   = regexp.MustCompile(`rtt min/avg/max/stddev = (\d+)`)
	curlTime   = regexp.MustCompile(`^([0-9]{3}) (\d+[.,]?\d*)$`)
	routerTime = regexp.MustCompile(`(?:(\d+)ms)?(\d+)us`)
)

func extract(re *regexp.Regexp, out []byte) result {
	m := re.FindSubmatch(out)
	if m == nil {
		return result{}
	}
	ms, err := strconv.ParseFloat(string(m[1]), 64)
	return result{ok: err == nil, ms: ms}
}

func (s spec) pingArgs() []string {
	var a []string
	switch s.via {
	case "netns", "vrf":
		a = []string{"ip", s.via, "exec", s.relay}
	case "":
		if s.remote {
			a = []string{"ssh", "-o", "ConnectTimeout=3", "-o", "StrictHostKeyChecking=no"}
			if s.key != "" {
				a = append(a, "-i", s.key)
			}
			if s.user != "" {
				a = append(a, "-l", s.user)
			}
			a = append(a, "--", s.relay)
		}
	}
	ping := "ping"
	if s.ipv6 {
		if _, err := exec.LookPath("ping6"); err == nil {
			ping = "ping6"
		}
	}
	p := []string{ping, "-c", "1"}
	if s.source != "" {
		flag := "-I"
		if s.system == "Darwin" {
			flag = "-S"
		}
		p = append(p, flag, s.source)
	}
	p = append(p, s.addr)
	// ssh joins remote arguments into a shell command.
	if s.via == "" && s.remote {
		for i, v := range p {
			p[i] = "'" + strings.ReplaceAll(v, "'", "'\\''") + "'"
		}
	}
	return append(a, p...)
}

func (t *target) probe(parent context.Context) result {
	timeout := time.Second
	if t.tcp != "" || t.url == "" && (t.via == "snmp" || t.via == "routeros_api") {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	switch {
	case t.tcp != "":
		for _, opt := range strings.Split(t.tcp, ",") {
			if port, ok := strings.CutPrefix(opt, "dstport:"); ok {
				out, err := exec.CommandContext(ctx, "hping3", "-S", t.addr, "-p", port, "-c", "1").CombinedOutput()
				if err == nil {
					return extract(tcpTime, out)
				}
			}
		}
		return result{}
	case t.url != "" && t.keep:
		return t.persistent(ctx)
	case t.url != "":
		args := []string{"-s", "-o", "/dev/null", "-w", "%{http_code} %{time_total}", "--max-time", "1.0"}
		if t.source != "" {
			args = append(args, "--interface", t.source)
		}
		// curl enforces its own timeout and may still report a response code.
		out, _ := exec.CommandContext(parent, "curl", append(args, "--", t.url)...).Output()
		m := curlTime.FindStringSubmatch(strings.TrimSpace(string(out)))
		if m == nil || m[1] == "000" {
			return result{}
		}
		sec, err := strconv.ParseFloat(strings.ReplaceAll(m[2], ",", "."), 64)
		return result{ok: err == nil, ms: sec * 1000}
	case t.via == "routeros_api":
		return t.router(ctx)
	case t.via == "snmp":
		out, _ := exec.CommandContext(ctx, "snmpping", "-Cc1", "-v", "2c", "-c", t.community, t.relay, t.addr).CombinedOutput()
		return extract(snmpTime, out)
	default:
		args := t.pingArgs()
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Env = append(cmd.Environ(), "LC_ALL=C")
		out, _ := cmd.Output()
		return extract(icmpTime, out)
	}
}

func (t *target) persistent(ctx context.Context) result {
	if t.transport == nil {
		d := &net.Dialer{}
		if t.source != "" {
			d.LocalAddr = &net.TCPAddr{IP: net.ParseIP(t.source)}
		}
		t.transport = &http.Transport{DialContext: d.DialContext, DisableCompression: true}
	}
	var start time.Time
	var reconnect bool
	// GotConn fires after DNS, TCP and TLS, also on a transparent retry.
	trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		reconnect = t.connected && !info.Reused
		t.connected = true
		start = time.Now()
	}}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), "GET", t.url, nil)
	if err != nil {
		return result{}
	}
	req.URL.User = nil
	req.Header.Set("User-Agent", "")
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := t.transport.RoundTrip(req)
	if err != nil {
		return result{}
	}
	defer resp.Body.Close()
	_, err = io.Copy(io.Discard, resp.Body)
	return result{ok: err == nil, ms: float64(time.Since(start)) / float64(time.Millisecond), reconnect: reconnect}
}

func (t *target) router(ctx context.Context) result {
	if t.transport == nil {
		t.transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: t.insecure}}
	}
	body, _ := json.Marshal(map[string]any{"address": t.addr, "count": 1})
	req, err := http.NewRequestWithContext(ctx, "POST", t.method+"://"+t.relay+"/rest/ping", strings.NewReader(string(body)))
	if err != nil {
		return result{}
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(t.username, t.password)
	resp, err := t.transport.RoundTrip(req)
	if err != nil {
		return result{}
	}
	defer resp.Body.Close()
	var details []struct {
		Loss any    `json:"packet-loss"`
		RTT  string `json:"min-rtt"`
	}
	if resp.StatusCode >= 400 || json.NewDecoder(resp.Body).Decode(&details) != nil || len(details) == 0 || fmt.Sprint(details[0].Loss) != "0" {
		return result{}
	}
	m := routerTime.FindStringSubmatch(details[0].RTT)
	if m == nil {
		return result{ok: true}
	}
	ms, _ := strconv.ParseFloat(m[1], 64)
	us, _ := strconv.ParseFloat(m[2], 64)
	return result{ok: true, ms: ms + us/1000}
}
