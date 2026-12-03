package front

import (
	"io"
	"net"
	"strconv"
	"time"

	"onionmail/internal/omcore"
)

// controlStatePoll is how often the gatekeeper re-reads the saved state.
// Previously the gate was decided once at front start: `om controlport
// enable|disable` or a port change took effect only after the whole
// container (or front) was restarted, and meanwhile connections to the
// control port failed or were silently proxied to the wrong port.
const controlStatePoll = 2 * time.Second

// startControlGate listens on the public loopback control address owned by
// the front and proxies connections to the private upstream address owned by
// the OnionMail server. The gate follows the saved state: when the control
// port is enabled, disabled or moved in om.json, the listener is reopened
// within controlStatePoll, without restarting the front.
func (s *Server) startControlGate() {
	enabled, port := omcore.ControlFromState(omcore.LoadState())
	var ln net.Listener
	if enabled {
		ln = s.listenControlGate(port)
	} else {
		s.logf("control gatekeeper disabled")
	}
	for {
		time.Sleep(controlStatePoll)
		newEnabled, newPort := omcore.ControlFromState(omcore.LoadState())
		if newEnabled == enabled && newPort == port {
			continue
		}
		enabled, port = newEnabled, newPort
		if ln != nil {
			_ = ln.Close()
			ln = nil
		}
		if !enabled {
			s.logf("control gatekeeper disabled")
			continue
		}
		ln = s.listenControlGate(port)
	}
}

func (s *Server) listenControlGate(port int) net.Listener {
	ln, err := net.Listen("tcp", net.JoinHostPort(omcore.ControlLocalIP, strconv.Itoa(port)))
	if err != nil {
		s.logf("control gatekeeper listen %d: %v", port, err)
		return nil
	}
	s.logf("control gatekeeper on %s:%d -> %s:%d", omcore.ControlLocalIP, port, omcore.ControlUpstreamIP, port)
	go s.acceptControlGate(ln, port)
	return ln
}

func (s *Server) acceptControlGate(ln net.Listener, port int) {
	for {
		c, err := ln.Accept()
		if err != nil {
			s.logf("control gatekeeper stopped: %v", err)
			return
		}
		go s.proxyControl(c, port)
	}
}

// proxyControl bridges one telnet control session to the upstream server.
// During the server start (or right after `om restart`) the upstream port is
// not open yet; instead of dropping the connection immediately we retry for
// up to 30 seconds, so a telnet session opened a bit early still connects
// instead of failing with a transport error.
func (s *Server) proxyControl(c net.Conn, port int) {
	defer c.Close()
	up := s.dialControlUpstream(port)
	if up == nil {
		return
	}
	defer up.Close()
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(up, c)
		if tc, ok := up.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(c, up)
		if tc, ok := c.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		done <- struct{}{}
	}()
	<-done
	select {
	case <-done:
	case <-time.After(30 * time.Second):
	}
}

// dialControlUpstream dials the private upstream control address, retrying
// for up to 30 seconds while the server boots.
func (s *Server) dialControlUpstream(port int) net.Conn {
	addr := net.JoinHostPort(omcore.ControlUpstreamIP, strconv.Itoa(port))
	deadline := time.Now().Add(30 * time.Second)
	var lastErr error
	for {
		up, err := net.DialTimeout("tcp", addr, 2*time.Second)
		if err == nil {
			return up
		}
		lastErr = err
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	s.logf("control gatekeeper upstream %d: %v", port, lastErr)
	return nil
}
