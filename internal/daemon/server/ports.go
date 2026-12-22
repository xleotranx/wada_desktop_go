package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"wada-desktop-go/internal/daemon/ports"
	"wada-desktop-go/internal/protocol"
)

const (
	maxProxyHTTPBodyBytes = 8 << 20
	proxyDialTimeout      = 5 * time.Second
)

type proxyStream struct {
	in     chan []byte
	closed chan struct{}
	once   sync.Once
	mu     sync.Mutex
	conn   net.Conn
}

func newProxyStream() *proxyStream {
	return &proxyStream{
		in:     make(chan []byte, 64),
		closed: make(chan struct{}),
	}
}

func (st *proxyStream) setConn(conn net.Conn) bool {
	st.mu.Lock()
	select {
	case <-st.closed:
		st.mu.Unlock()
		_ = conn.Close()
		return false
	default:
		st.conn = conn
		st.mu.Unlock()
		return true
	}
}

func (st *proxyStream) enqueue(data []byte) bool {
	select {
	case <-st.closed:
		return false
	default:
	}
	select {
	case st.in <- data:
		return true
	case <-st.closed:
		return false
	default:
		// Stream backpressure overflow; tear it down cleanly.
		st.stop()
		return false
	}
}

func (st *proxyStream) stop() {
	st.once.Do(func() {
		close(st.closed)
		st.mu.Lock()
		conn := st.conn
		st.conn = nil
		st.mu.Unlock()
		if conn != nil {
			_ = conn.Close()
		}
	})
}

func (s *Server) handlePorts(ctx context.Context, method string, payload json.RawMessage) (any, *protocol.RPCError, bool) {
	if s.ports == nil {
		return nil, nil, false
	}
	switch method {
	case protocol.MethodPortsList:
		return s.ports.List(), nil, true

	case protocol.MethodPortOpen:
		var req protocol.PortOpenRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, invalidErr(err), true
		}
		// Never trust client-asserted TrustedService; derive it from wada.json trust.
		req.TrustedService = s.isTrustedWorkspaceService(ctx, req.Workspace, req.Service, req.Port)
		f, err := s.ports.Open(req, "owner")
		if err != nil {
			return nil, invalidErr(err), true
		}
		return f, nil, true

	case protocol.MethodPortClose:
		var req protocol.PortCloseRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, invalidErr(err), true
		}
		f, err := s.ports.Close(req.ID, req.Port)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return nil, &protocol.RPCError{Code: protocol.ErrCodeNotFound, Message: err.Error()}, true
			}
			return nil, backendErr(err), true
		}
		return f, nil, true

	case protocol.MethodPortHTTPProxy:
		var req protocol.PortHTTPProxyRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, invalidErr(err), true
		}
		resp, rpcErr := s.proxyHTTP(ctx, req)
		if rpcErr != nil {
			return nil, rpcErr, true
		}
		return resp, nil, true
	}
	return nil, nil, false
}

func (s *Server) proxyHTTP(ctx context.Context, req protocol.PortHTTPProxyRequest) (protocol.PortHTTPProxyResponse, *protocol.RPCError) {
	f, ok := s.ports.Get(req.ID)
	if !ok {
		return protocol.PortHTTPProxyResponse{}, &protocol.RPCError{Code: protocol.ErrCodeNotFound, Message: ports.ErrNotFound.Error()}
	}
	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
	}
	targetPath := req.Path
	if targetPath == "" || !strings.HasPrefix(targetPath, "/") {
		targetPath = "/" + targetPath
	}
	targetURL := fmt.Sprintf("http://127.0.0.1:%d%s", f.Port, targetPath)
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	hreq, err := http.NewRequestWithContext(pctx, method, targetURL, bytes.NewReader(req.Body))
	if err != nil {
		return protocol.PortHTTPProxyResponse{}, invalidErr(err)
	}
	for k, v := range req.Headers {
		if strings.EqualFold(k, "Host") || strings.EqualFold(k, "Connection") || strings.EqualFold(k, "Content-Length") {
			continue
		}
		hreq.Header.Set(k, v)
	}
	cli := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	hresp, err := cli.Do(hreq)
	if err != nil {
		return protocol.PortHTTPProxyResponse{}, backendErr(err)
	}
	defer hresp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(hresp.Body, maxProxyHTTPBodyBytes))
	if err != nil {
		return protocol.PortHTTPProxyResponse{}, backendErr(err)
	}
	headers := map[string]string{}
	for k, vals := range hresp.Header {
		if len(vals) > 0 {
			headers[k] = vals[0]
		}
	}
	return protocol.PortHTTPProxyResponse{
		Status:  hresp.StatusCode,
		Headers: headers,
		Body:    body,
	}, nil
}

func (c *clientConn) handleProxyFrame(op byte, body []byte) {
	if c.server.ports == nil {
		return
	}
	streamID, payload, err := protocol.DecodeProxyFrame(body)
	if err != nil {
		return
	}
	switch op {
	case protocol.OpProxyOpen:
		forwardID := string(payload)
		f, ok := c.server.ports.Get(forwardID)
		if !ok {
			c.enqueue(websocket.BinaryMessage, protocol.EncodeProxyFrame(protocol.OpProxyError, streamID, []byte("port forward not found")))
			return
		}
		st := newProxyStream()
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return
		}
		if c.proxyStreams == nil {
			c.proxyStreams = map[uint32]*proxyStream{}
		}
		if prev := c.proxyStreams[streamID]; prev != nil {
			prev.stop()
		}
		c.proxyStreams[streamID] = st
		c.mu.Unlock()

		addr := fmt.Sprintf("127.0.0.1:%d", f.Port)
		c.server.wg.Add(1)
		go func() {
			defer c.server.wg.Done()
			defer func() {
				st.stop()
				c.mu.Lock()
				if cur := c.proxyStreams[streamID]; cur == st {
					delete(c.proxyStreams, streamID)
				}
				c.mu.Unlock()
				c.enqueue(websocket.BinaryMessage, protocol.EncodeProxyFrame(protocol.OpProxyClose, streamID, nil))
			}()

			conn, derr := net.DialTimeout("tcp", addr, proxyDialTimeout)
			if derr != nil {
				c.enqueue(websocket.BinaryMessage, protocol.EncodeProxyFrame(protocol.OpProxyError, streamID, []byte(derr.Error())))
				return
			}
			if !st.setConn(conn) {
				return
			}

			var wwg sync.WaitGroup
			wwg.Add(1)
			go func() {
				defer wwg.Done()
				for {
					select {
					case <-st.closed:
						return
					case chunk := <-st.in:
						_ = conn.SetWriteDeadline(time.Now().Add(binaryFrameTimeout))
						if _, werr := conn.Write(chunk); werr != nil {
							st.stop()
							return
						}
					}
				}
			}()

			buf := make([]byte, protocol.ProxyMaxChunkBytes)
			for {
				n, rerr := conn.Read(buf)
				if n > 0 {
					chunk := make([]byte, n)
					copy(chunk, buf[:n])
					c.enqueue(websocket.BinaryMessage, protocol.EncodeProxyFrame(protocol.OpProxyData, streamID, chunk))
				}
				if rerr != nil {
					break
				}
			}
			st.stop()
			wwg.Wait()
		}()

	case protocol.OpProxyData:
		c.mu.Lock()
		st := c.proxyStreams[streamID]
		c.mu.Unlock()
		if st != nil && len(payload) > 0 {
			cp := make([]byte, len(payload))
			copy(cp, payload)
			st.enqueue(cp)
		}

	case protocol.OpProxyClose:
		c.mu.Lock()
		st := c.proxyStreams[streamID]
		delete(c.proxyStreams, streamID)
		c.mu.Unlock()
		if st != nil {
			st.stop()
		}
	}
}

func (c *clientConn) closeProxyConns() {
	c.mu.Lock()
	streams := make([]*proxyStream, 0, len(c.proxyStreams))
	for id, st := range c.proxyStreams {
		streams = append(streams, st)
		delete(c.proxyStreams, id)
	}
	c.mu.Unlock()
	for _, st := range streams {
		st.stop()
	}
}

func (s *Server) isTrustedWorkspaceService(ctx context.Context, workspaceID, serviceName string, port int) bool {
	if workspaceID == "" || serviceName == "" || port <= 0 || s.workspaces == nil {
		return false
	}
	cfg, err := s.workspaces.LoadConfig(ctx, workspaceID)
	if err != nil || !cfg.Trusted || cfg.PortBase <= 0 {
		return false
	}
	for i, svc := range cfg.Config.Services {
		if svc.Name == serviceName && cfg.PortBase+i == port {
			return true
		}
	}
	return false
}
