package shell

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/adrianliechti/roomette/vsock"
)

// forwardPorts opens each listening guest port on the host's loopback, as
// WSL and Lima do, until the guest stops reporting. A report is one line
// with all the ports, sent whenever the set changes.
func forwardPorts(ctx context.Context, sockets *vsock.Device, report io.Reader) error {
	f := portForwarder{ctx: ctx, sockets: sockets, open: map[uint16]*forward{}}
	defer f.close()
	lines := bufio.NewScanner(report)
	for lines.Scan() {
		want := map[uint16]bool{}
		for _, field := range strings.Fields(lines.Text()) {
			if port, err := strconv.ParseUint(field, 10, 16); err == nil && port != 0 {
				want[uint16(port)] = true
			}
		}
		f.update(want)
	}
	return lines.Err()
}

type portForwarder struct {
	ctx     context.Context
	sockets *vsock.Device
	// A port that the host already uses maps to nil until the guest
	// stops listening, so it is not retried every report.
	open  map[uint16]*forward
	conns sync.WaitGroup
}

type forward struct {
	listeners []net.Listener
	wg        sync.WaitGroup
}

func (f *portForwarder) update(want map[uint16]bool) {
	for port, fw := range f.open {
		if !want[port] {
			fw.close()
			delete(f.open, port)
		}
	}
	for port := range want {
		if _, ok := f.open[port]; !ok {
			f.open[port] = f.start(port)
		}
	}
}

// close stops listening. Connections end with the guest.
func (f *portForwarder) close() {
	for _, fw := range f.open {
		fw.close()
	}
	f.conns.Wait()
}

func (fw *forward) close() {
	if fw == nil {
		return
	}
	for _, ln := range fw.listeners {
		ln.Close()
	}
	fw.wg.Wait()
}

// start listens on the host's 127.0.0.1 and, where available, ::1. It
// leaves a port alone that a host program serves, including one bound to
// all addresses, which macOS would otherwise let a loopback bind shadow.
func (f *portForwarder) start(port uint16) *forward {
	p := strconv.Itoa(int(port))
	for _, ip := range []string{"127.0.0.1", "::1"} {
		if c, err := net.DialTimeout("tcp", net.JoinHostPort(ip, p), 100*time.Millisecond); err == nil {
			c.Close()
			return nil
		}
	}
	fw := &forward{}
	for i, ip := range []string{"127.0.0.1", "::1"} {
		ln, err := net.Listen("tcp", net.JoinHostPort(ip, p))
		if err != nil {
			if i == 0 {
				return nil
			}
			continue
		}
		fw.listeners = append(fw.listeners, ln)
		fw.wg.Go(func() { f.accept(ln, port) })
	}
	return fw
}

// accept serves one host listener. Its connections outlive it when the guest
// service stops listening, as they would on the guest itself.
func (f *portForwarder) accept(ln net.Listener, port uint16) {
	stop := context.AfterFunc(f.ctx, func() { ln.Close() })
	defer stop()
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		f.conns.Go(func() {
			defer c.Close()
			// The guest connects the stream to the port that its first
			// line names, on its loopback.
			g, err := f.sockets.Dial(f.ctx, guestForwardPort)
			if err != nil {
				return
			}
			defer g.Close()
			if _, err := fmt.Fprintln(g, port); err != nil {
				return
			}
			stop := context.AfterFunc(f.ctx, func() {
				c.Close()
				g.Close()
			})
			defer stop()
			relay(c, g)
		})
	}
}

// relay copies both ways and passes on each half-close, so a client that
// finishes sending still receives the whole reply. A failed side ends both.
func relay(a, b net.Conn) {
	var wg sync.WaitGroup
	half := func(dst, src net.Conn) {
		_, err := io.Copy(dst, src)
		cw, ok := dst.(interface{ CloseWrite() error })
		if err != nil || !ok || cw.CloseWrite() != nil {
			a.Close()
			b.Close()
		}
	}
	wg.Go(func() { half(a, b) })
	half(b, a)
	wg.Wait()
}
