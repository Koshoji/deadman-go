package main

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/uniseg"
)

type layout struct{ width, height, hostLen, addrLen, addr, ref, res, limit int }

func measure(rows []*target, w, h int) layout {
	l := layout{width: w, height: h, hostLen: 9, addrLen: 8}
	for _, t := range rows {
		if t != nil {
			l.hostLen = max(l.hostLen, utf8.RuneCountInString(t.name))
			l.addrLen = max(l.addrLen, utf8.RuneCountInString(t.address()))
		}
	}
	l.hostLen = min(l.hostLen, 20)
	if l.addrLen > 40 {
		l.addrLen = 40
	} else {
		l.addrLen += 5
	}
	l.addr = 4 + l.hostLen
	l.ref = l.addr + l.addrLen + 1
	l.res = l.ref + len(" LOSS  RTT  AVG  SNT") + 2
	l.limit = w - l.res
	if l.limit < 10 {
		shift := 13 - l.limit
		l.ref -= shift
		l.res -= shift
		l.limit = 10
	}
	return l
}

func draw(sc tcell.Screen, rows []*target, host string, scale, step, arrow int) {
	w, h := sc.Size()
	l := measure(rows, w, h)
	normal := tcell.StyleDefault
	bold := normal.Bold(true)
	sc.Clear()
	put := func(x, y int, s string, style tcell.Style) {
		if x < 0 || y >= h {
			return
		}
		for _, c := range s {
			if x >= w {
				break
			}
			if c < ' ' {
				continue
			}
			sc.SetContent(x, y, c, nil, style)
			x += max(1, uniseg.StringWidth(string(c)))
		}
	}
	put((w-8)/2, 0, "Dead Man", bold)
	if step >= 0 {
		host += " " + string("|/-\\"[step%4])
	}
	put(3, 1, host, bold)
	const version = "[ver 22.02.10]"
	put(w-3-len(version), 1, version, bold)
	put(3, 2, fmt.Sprintf("RTT Scale %dms. Keys: (r)efresh", scale), normal)
	put(3, 4, "HOSTNAME", bold)
	put(l.addr, 4, "ADDRESS", bold)
	put(l.ref, 4, " LOSS  RTT  AVG  SNT  RESULT", bold)
	for i, t := range rows {
		y := 5 + i
		if y >= h {
			break
		}
		if i == arrow || arrow == -2 && t != nil {
			put(0, y, " > ", normal)
		}
		if t == nil {
			put(3, y, strings.Repeat("-", max(0, w-6)), normal)
			continue
		}
		style := bold
		if t.up {
			style = normal
		}
		put(3, y, fmt.Sprintf("%.*s", l.hostLen, t.name), style)
		put(l.addr, y, fmt.Sprintf("%.*s", l.addrLen, t.address()), style)
		loss := int(float64(t.lost) / float64(max(1, t.sent)) * 100)
		put(l.ref, y, fmt.Sprintf(" %3d%% %4d %4d %4d  ", loss, int(t.rtt), int(t.avg), t.sent), style)
		for n, c := range t.history {
			if l.res+n >= w-3 {
				break
			}
			color := tcell.ColorGreen
			if c == 'X' {
				color = tcell.ColorMaroon
			}
			put(l.res+n, y, string(c), normal.Foreground(color))
		}
		put(w-3, y, "   ", normal)
	}
	sc.ShowCursor(0, 0)
	sc.Show()
}
