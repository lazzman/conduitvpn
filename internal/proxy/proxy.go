// Package proxy implements the single-port dual-protocol listener
// (HTTP + SOCKS5, sniffed from the first byte) and relays connections
// through the tunnel's default route.
package proxy

import (
	"bufio"
	"context"
	"errors"
	"net"
	"strconv"
	"sync"
	"time"

	"conduitvpn/internal/egress"
	"conduitvpn/internal/logx"
)

// Server is a dual-protocol proxy listener.
type Server struct {
	host     string
	port     int
	user     string
	pass     string
	authOn   bool
	dns      string
	maxConns int
	egress   *egress.Controller

	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	listener net.Listener
	limit    chan struct{}
	conns    map[net.Conn]struct{}
	wg       sync.WaitGroup
	closed   bool
}

func New(host string, port int, user, pass, dnsServer string, maxConns int, egressCtl *egress.Controller) *Server {
	if maxConns < 1 {
		maxConns = 512
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Server{
		host:     host,
		port:     port,
		user:     user,
		pass:     pass,
		authOn:   user != "" || pass != "",
		dns:      dnsServer,
		maxConns: maxConns,
		limit:    make(chan struct{}, maxConns),
		egress:   egressCtl,
		ctx:      ctx,
		cancel:   cancel,
		conns:    make(map[net.Conn]struct{}),
	}
}

func (s *Server) Addr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener == nil {
		return nil
	}
	return s.listener.Addr()
}

// Start begins accepting connections in the background.
func (s *Server) Start() error {
	ln, err := net.Listen("tcp", net.JoinHostPort(s.host, strconv.Itoa(s.port)))
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = ln.Close()
		return errors.New("proxy server closed")
	}
	s.listener = ln
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		s.acceptLoop(ln)
	}()
	return nil
}

// Close stops accepting new connections, cancels in-flight dials, immediately
// closes all active client and upstream sockets, and waits for handler
// goroutines to exit so disabled/rebound inbounds cannot keep forwarding.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.wg.Wait()
		return nil
	}
	s.closed = true
	ln := s.listener
	cancel := s.cancel
	active := make([]net.Conn, 0, len(s.conns))
	for conn := range s.conns {
		active = append(active, conn)
	}
	clear(s.conns)
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	var err error
	if ln != nil {
		err = ln.Close()
	}
	for _, conn := range active {
		_ = conn.Close()
	}
	s.wg.Wait()
	return err
}

func (s *Server) trackConn(conn net.Conn) bool {
	if conn == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.conns[conn] = struct{}{}
	return true
}

func (s *Server) untrackConn(conn net.Conn) {
	if conn == nil {
		return
	}
	s.mu.Lock()
	delete(s.conns, conn)
	s.mu.Unlock()
}

func (s *Server) acceptLoop(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if s.isClosed() {
				return
			}
			logx.Warn("proxy accept failed", "err", err)
			time.Sleep(200 * time.Millisecond)
			continue
		}
		if tcp, ok := conn.(*net.TCPConn); ok {
			_ = tcp.SetKeepAlive(true)
			_ = tcp.SetKeepAlivePeriod(60 * time.Second)
		}
		select {
		case s.limit <- struct{}{}:
		default:
			_ = conn.Close()
			continue
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			<-s.limit
			_ = conn.Close()
			return
		}
		s.conns[conn] = struct{}{}
		s.wg.Add(1)
		s.mu.Unlock()
		go func() {
			defer func() {
				s.untrackConn(conn)
				<-s.limit
				s.wg.Done()
			}()
			s.handle(conn)
		}()
	}
}

func (s *Server) handle(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	br := bufio.NewReaderSize(conn, 32*1024)
	first, err := br.Peek(1)
	if err != nil {
		return
	}
	switch {
	case first[0] == 0x05: // SOCKS5 greeting
		s.handleSocks5(conn, br)
	default:
		s.handleHTTP(conn, br)
	}
}

func (s *Server) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}
