package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gdamore/tcell/v2"
	flag "github.com/spf13/pflag"
)

type options struct {
	path, logdir string
	scale        int
	async, blink bool
}

func main() {
	var o options
	flag.IntVarP(&o.scale, "scale", "s", 10, "scale of ping RTT bar gap (ms)")
	flag.BoolVarP(&o.async, "async-mode", "a", false, "send ping asynchronously")
	flag.BoolVarP(&o.blink, "blink-arrow", "b", false, "blink arrow in async mode")
	flag.StringVarP(&o.logdir, "logging", "l", "", "directory for log files")
	help := flag.BoolP("help", "h", false, "show this help message and exit")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: %s [-h] [-s SCALE] [-a] [-b] [-l LOGDIR] configfile\n", filepath.Base(os.Args[0]))
		flag.PrintDefaults()
	}
	flag.Parse()
	if *help {
		flag.Usage()
		return
	}
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	o.path = flag.Arg(0)
	if err := run(o); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func logRow(dir string, t *target) error {
	if dir == "" || t == nil {
		return nil
	}
	if filepath.Base(t.name) != t.name || !filepath.IsLocal(t.name) {
		return fmt.Errorf("invalid log name %q", t.name)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, t.name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	number := func(v float64) string {
		str := strconv.FormatFloat(v, 'f', -1, 64)
		if t.lost < t.sent {
			if !strings.Contains(str, ".") {
				str += ".0"
			}
		}
		return str
	}
	_, err = fmt.Fprintln(f, time.Now().Format("2006-01-02 15:04:05.000000"), number(t.rtt), number(t.avg), t.sent)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func run(o options) error {
	specs, err := readConfig(o.path)
	if err != nil {
		return err
	}
	rows := reconcile(nil, specs)
	name, _ := os.Hostname()
	host := "From: " + name
	if ips, err := net.LookupIP(name); err == nil {
		for _, ip := range ips {
			if ip.To4() != nil {
				host += " (" + ip.String() + ")"
				break
			}
		}
	}
	// curses uses ANSI palette colors even when NO_COLOR is set.
	os.Unsetenv("NO_COLOR")
	sc, err := tcell.NewScreen()
	if err != nil {
		return err
	}
	if err = sc.Init(); err != nil {
		return err
	}
	defer sc.Fini()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGHUP, syscall.SIGTERM, os.Interrupt)
	defer signal.Stop(signals)
	events := make(chan tcell.Event, 8)
	stop := make(chan struct{})
	defer close(stop)
	go sc.ChannelEvents(events, stop)

	arrow, step := -1, -1
	if o.async {
		step = 0
	}
	render := func() { draw(sc, rows, host, o.scale, step, arrow) }
	logAll := func() error {
		for _, t := range rows {
			if err := logRow(o.logdir, t); err != nil {
				return err
			}
		}
		return nil
	}
	if err := logAll(); err != nil {
		return err
	}

	// All display and history changes belong to this event loop. Workers
	// only touch their own connection and return one measurement per round.
	type sample struct {
		index int
		r     result
	}
	done := make(chan sample, len(rows))
	timer := time.NewTimer(0)
	defer timer.Stop()
	var pending int
	var batch []sample
	var collecting bool
	var started time.Time
	var reload bool
	next := 0
	record := func(s sample, limit int) error {
		t := rows[s.index]
		t.record(s.r, o.scale, limit)
		return logRow(o.logdir, t)
	}
	launch := func(i int) {
		pending++
		t, ch := rows[i], done
		go func() { ch <- sample{i, t.probe(ctx)} }()
	}
	for {
		select {
		case sig := <-signals:
			if sig != syscall.SIGHUP {
				return nil
			}
			if o.path != "-" {
				reload = true
				if pending == 0 && !collecting {
					timer.Reset(0)
				}
			}
		case ev, ok := <-events:
			if !ok {
				return nil
			}
			switch e := ev.(type) {
			case *tcell.EventResize:
				render()
				sc.Sync()
			case *tcell.EventKey:
				if e.Key() == tcell.KeyCtrlC {
					return nil
				}
				if e.Rune() == 'r' {
					for _, t := range rows {
						if t != nil {
							t.stats = stats{}
						}
					}
					batch = nil
					if err := logAll(); err != nil {
						return err
					}
					render()
				}
			}
		case s := <-done:
			pending--
			if o.async {
				batch = append(batch, s)
				if pending == 0 {
					timer.Reset(max(0, time.Second-time.Since(started)))
				}
			} else {
				w, h := sc.Size()
				if err := record(s, measure(rows, w, h).limit); err != nil {
					return err
				}
				render()
				timer.Reset(50 * time.Millisecond)
			}
		case <-timer.C:
			if collecting {
				collecting = false
				w, h := sc.Size()
				limit := measure(rows, w, h).limit
				for _, s := range batch {
					if err := record(s, limit); err != nil {
						return err
					}
				}
				batch = nil
				arrow = -1
				step++
				render()
				if reload {
					timer.Reset(0)
				} else {
					timer.Reset(time.Second)
				}
				continue
			}
			if reload {
				reload = false
				specs, err = readConfig(o.path)
				if err == nil {
					rows = reconcile(rows, specs)
					done = make(chan sample, len(rows))
					next = 0
				} else {
					sc.Beep()
				}
			}
			arrow = -1
			if o.async {
				step++
				if o.blink {
					arrow = -2
				}
				render()
				collecting = true
				started = time.Now()
				for i, t := range rows {
					if t != nil {
						launch(i)
					}
				}
				if pending == 0 {
					timer.Reset(time.Second)
				}
			} else {
				for next < len(rows) && rows[next] == nil {
					next++
				}
				if next == len(rows) {
					arrow = next - 1
					next = 0
					timer.Reset(time.Second)
				} else {
					arrow = next
					launch(next)
					next++
				}
				render()
			}
		}
	}
}
