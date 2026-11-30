// Package readiness implements the Docker frontend inside the Druid runtime image.
package readiness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/highcard-dev/daemon/internal/core/domain"
)

const Socket = "/tmp/druid-readiness.sock"

type Config struct {
	Ports []int
	Probe domain.ProbeConfig
}
type Member struct {
	Identity string
	Host     string
}
type Request struct {
	Epoch    string
	Revision uint64
	Member   *Member
}
type Status struct {
	Epoch    string
	Revision uint64
	Member   Member
	Health   domain.PortReadiness
	RX       uint64
	TX       uint64
}
type gate struct {
	mu                  sync.Mutex
	config              Config
	status              Status
	cancel              context.CancelFunc
	successes, failures int32
	rx, tx              atomic.Uint64
}

func Serve(ctx context.Context, c Config) error {
	g := &gate{config: c, status: Status{Epoch: uuid.NewString(), Health: domain.PortReadiness{State: "notReady", Reason: "NoCandidate", Desired: 1, ObservedAt: time.Now().UTC()}}}
	// A stopped container retains its filesystem and socket inode on restart.
	if err := os.Remove(Socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	control, err := net.Listen("unix", Socket)
	if err != nil {
		return err
	}
	defer control.Close()
	if err := os.Chmod(Socket, 0600); err != nil {
		return err
	}
	var listeners []net.Listener
	defer func() {
		for _, l := range listeners {
			l.Close()
		}
	}()
	for _, port := range c.Ports {
		l, err := net.Listen("tcp", ":"+strconv.Itoa(port))
		if err != nil {
			return err
		}
		listeners = append(listeners, l)
	}
	fail := make(chan error, len(listeners)+1)
	for i, l := range listeners {
		go func(l net.Listener, port int) {
			for {
				conn, err := l.Accept()
				if err != nil {
					fail <- err
					return
				}
				go g.forward(ctx, conn, port)
			}
		}(l, c.Ports[i])
	}
	go func() {
		for {
			conn, err := control.Accept()
			if err != nil {
				fail <- err
				return
			}
			go func() {
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(5 * time.Second))
				var req Request
				if json.NewDecoder(conn).Decode(&req) != nil {
					return
				}
				json.NewEncoder(conn).Encode(g.control(ctx, req))
			}()
		}
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-fail:
		return err
	}
}

// A nil member reads status. Replacing a member is a compare-and-swap against
// this frontend process and its most recently observed revision.
func (g *gate) control(ctx context.Context, req Request) Status {
	g.mu.Lock()
	defer g.mu.Unlock()
	if req.Member != nil && req.Epoch == g.status.Epoch && req.Revision == g.status.Revision && g.status.Member != *req.Member {
		if g.cancel != nil {
			g.cancel()
		}
		g.status.Revision++
		g.status.Member = *req.Member
		g.successes, g.failures = 0, 0
		g.status.Health = domain.PortReadiness{State: "notReady", Reason: "NoCandidate", Desired: 1, Generation: req.Member.Identity, ObservedAt: time.Now().UTC()}
		if req.Member.Identity != "" {
			var probeCtx context.Context
			probeCtx, g.cancel = context.WithCancel(ctx)
			g.status.Health.Reason = "Starting"
			go g.monitor(probeCtx, *req.Member, g.status.Revision)
		}
	}
	s := g.status
	s.RX = g.rx.Load()
	s.TX = g.tx.Load()
	return s
}

func (g *gate) monitor(ctx context.Context, m Member, revision uint64) {
	c := g.config.Probe
	timer := time.NewTimer(time.Duration(c.InitialDelaySeconds) * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		started := time.Now()
		reason := probe(ctx, c, m.Host)
		g.mu.Lock()
		if ctx.Err() != nil || revision != g.status.Revision {
			g.mu.Unlock()
			return
		}
		g.observe(reason)
		g.mu.Unlock()
		timer.Reset(time.Until(started.Add(time.Duration(c.PeriodSeconds) * time.Second)))
	}
}

// observe applies one probe result under the gate lock, shared with transport
// failures so admission always requires consecutive successes.
func (g *gate) observe(reason string) {
	if reason == "" {
		g.failures = 0
		if g.successes < g.config.Probe.SuccessThreshold {
			g.successes++
		}
		if g.successes >= g.config.Probe.SuccessThreshold {
			g.status.Health.Ready = 1
			g.status.Health.State = "ready"
			g.status.Health.Reason = ""
		}
	} else {
		g.successes = 0
		if g.failures < g.config.Probe.FailureThreshold {
			g.failures++
		}
		if g.failures >= g.config.Probe.FailureThreshold || g.status.Health.Ready == 0 {
			g.status.Health.Ready = 0
			g.status.Health.State = "notReady"
			g.status.Health.Reason = reason
		}
	}
	g.status.Health.ObservedAt = time.Now().UTC()
}

func probe(ctx context.Context, c domain.ProbeConfig, host string) string {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(c.TimeoutSeconds)*time.Second)
	defer cancel()
	addr := net.JoinHostPort(host, strconv.Itoa(c.Port))
	if c.Kind == "tcp" {
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		if err != nil {
			return probeError(err)
		}
		conn.Close()
		return ""
	}
	path, err := url.ParseRequestURI(c.Path)
	if err != nil {
		return "InvalidPath"
	}
	path.Scheme = "http"
	path.Host = addr
	req, err := http.NewRequestWithContext(ctx, "GET", path.String(), nil)
	if err != nil {
		return "InvalidPath"
	}
	req.Header.Set("User-Agent", "druid-readiness")
	req.Header.Set("Accept", "*/*")
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Hostname() != host {
			return http.ErrUseLastResponse
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		return probeError(err)
	}
	resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 400 {
		return ""
	}
	return fmt.Sprintf("HTTP%d", resp.StatusCode)
}
func probeError(err error) string {
	var n net.Error
	if errors.As(err, &n) && n.Timeout() {
		return "Timeout"
	}
	return "ProbeFailed"
}

type countedWriter struct {
	io.Writer
	n *atomic.Uint64
}

func (w countedWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	w.n.Add(uint64(n))
	return n, err
}

func (g *gate) forward(ctx context.Context, client net.Conn, port int) {
	defer client.Close()
	g.mu.Lock()
	s := g.status
	g.mu.Unlock()
	if s.Health.Ready == 0 {
		return
	}
	backend, err := (&net.Dialer{Timeout: time.Duration(g.config.Probe.TimeoutSeconds) * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(s.Member.Host, strconv.Itoa(port)))
	if err != nil {
		g.mu.Lock()
		if g.status.Revision == s.Revision {
			g.successes, g.failures = 0, 0
			g.status.Health.Ready = 0
			g.status.Health.State = "notReady"
			g.status.Health.Reason = "ConnectionFailed"
			g.status.Health.ObservedAt = time.Now().UTC()
		}
		g.mu.Unlock()
		return
	}
	defer backend.Close()
	// Recheck eligibility after the dial in case a probe or replacement withdrew it.
	g.mu.Lock()
	ok := g.status.Revision == s.Revision && g.status.Health.Ready > 0
	g.mu.Unlock()
	if !ok {
		return
	}
	done := make(chan struct{})
	go func() {
		io.Copy(countedWriter{backend, &g.rx}, client)
		backend.(*net.TCPConn).CloseWrite()
		close(done)
	}()
	io.Copy(countedWriter{client, &g.tx}, backend)
	client.(*net.TCPConn).CloseWrite()
	<-done
}

func Control(input io.Reader, output io.Writer) error {
	conn, err := net.DialTimeout("unix", Socket, time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	var req Request
	if err := json.NewDecoder(input).Decode(&req); err != nil {
		return err
	}
	if err := json.NewEncoder(conn).Encode(&req); err != nil {
		return err
	}
	_, err = io.Copy(output, conn)
	return err
}
