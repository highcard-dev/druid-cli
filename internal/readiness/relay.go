package readiness

import (
	"context"
	"io"
	"net"
	"sync"
	"time"
)

// Relay one sibling service into an isolated worker network. Docker resolves
// the qualified upstream name on the deployment bridge on each new flow.
func Relay(ctx context.Context, protocol, upstream, port string) error {
	addr := net.JoinHostPort(upstream, port)
	if protocol == "udp" {
		return relayUDP(ctx, addr, port)
	}
	l, err := net.Listen("tcp", ":"+port)
	if err != nil {
		return err
	}
	defer l.Close()
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer c.Close()
			target, err := net.DialTimeout("tcp", addr, 5*time.Second)
			if err != nil {
				return
			}
			defer target.Close()
			done := make(chan struct{})
			go func() { io.Copy(target, c); target.(*net.TCPConn).CloseWrite(); close(done) }()
			io.Copy(c, target)
			c.(*net.TCPConn).CloseWrite()
			<-done
		}()
	}
}

func relayUDP(ctx context.Context, addr, port string) error {
	socket, err := net.ListenPacket("udp", ":"+port)
	if err != nil {
		return err
	}
	defer socket.Close()
	stop := context.AfterFunc(ctx, func() { socket.Close() })
	defer stop()
	var mu sync.Mutex
	sessions := map[string]net.Conn{}
	defer func() {
		mu.Lock()
		defer mu.Unlock()
		for _, s := range sessions {
			s.Close()
		}
	}()
	buf := make([]byte, 65535)
	for {
		n, peer, err := socket.ReadFrom(buf)
		if err != nil {
			return err
		}
		key := peer.String()
		mu.Lock()
		target := sessions[key]
		mu.Unlock()
		if target == nil {
			target, err = net.DialTimeout("udp", addr, 5*time.Second)
			if err != nil {
				continue
			}
			mu.Lock()
			sessions[key] = target
			mu.Unlock()
			go func(c net.Conn, peer net.Addr, key string) {
				defer func() { mu.Lock(); delete(sessions, key); mu.Unlock(); c.Close() }()
				b := make([]byte, 65535)
				for {
					c.SetReadDeadline(time.Now().Add(time.Minute))
					n, err := c.Read(b)
					if err != nil {
						return
					}
					if _, err := socket.WriteTo(b[:n], peer); err != nil {
						return
					}
				}
			}(target, peer, key)
		}
		target.SetReadDeadline(time.Now().Add(time.Minute))
		target.Write(buf[:n])
	}
}
