package client

import (
	"context"
	"fmt"
	"net"
	"sync"
	"sync/atomic"

	"wada-desktop-go/internal/protocol"
)

const clientProxyQueueSize = 64

type clientProxyStream struct {
	conn     net.Conn
	mu       sync.Mutex
	in       chan []byte
	closed   chan struct{}
	eof      bool
	stopOnce sync.Once
}

func newClientProxyStream(conn net.Conn, onDone func()) *clientProxyStream {
	st := &clientProxyStream{
		conn:   conn,
		in:     make(chan []byte, clientProxyQueueSize),
		closed: make(chan struct{}),
	}
	go func() {
		defer func() {
			st.stop()
			if onDone != nil {
				onDone()
			}
		}()
		for {
			select {
			case <-st.closed:
				return
			case chunk, ok := <-st.in:
				if !ok {
					// Graceful remote EOF: all queued chunks have been written.
					return
				}
				if _, err := st.conn.Write(chunk); err != nil {
					return
				}
			}
		}
	}()
	return st
}

func (st *clientProxyStream) enqueue(data []byte) bool {
	st.mu.Lock()
	if st.eof {
		st.mu.Unlock()
		return false
	}
	select {
	case <-st.closed:
		st.mu.Unlock()
		return false
	case st.in <- data:
		st.mu.Unlock()
		return true
	default:
		st.mu.Unlock()
		// Slow local reader caused backpressure overflow; tear down stream without blocking readLoop.
		st.stop()
		return false
	}
}

// closeGraceful signals that no more remote data will arrive while letting the
// writer goroutine flush already-queued chunks before closing the local socket.
func (st *clientProxyStream) closeGraceful() {
	st.mu.Lock()
	if !st.eof {
		st.eof = true
		close(st.in)
	}
	st.mu.Unlock()
}

func (st *clientProxyStream) stop() {
	st.stopOnce.Do(func() {
		close(st.closed)
		if st.conn != nil {
			_ = st.conn.Close()
		}
	})
}

var nextProxyStream atomic.Uint32

// ListPorts lists active localhost port forwards on the connected daemon.
func (c *Client) ListPorts(ctx context.Context) ([]protocol.PortForward, error) {
	var out []protocol.PortForward
	return out, c.Call(ctx, protocol.MethodPortsList, nil, &out)
}

// OpenPort opens (or updates) an authorized localhost port forward on wadad.
func (c *Client) OpenPort(ctx context.Context, req protocol.PortOpenRequest) (protocol.PortForward, error) {
	var out protocol.PortForward
	return out, c.Call(ctx, protocol.MethodPortOpen, req, &out)
}

// ClosePort closes an active port forward on wadad.
func (c *Client) ClosePort(ctx context.Context, req protocol.PortCloseRequest) (protocol.PortForward, error) {
	var out protocol.PortForward
	return out, c.Call(ctx, protocol.MethodPortClose, req, &out)
}

// ProxyHTTP sends a single HTTP request through the encrypted tunnel to a
// forwarded port on the daemon host (used by web/PWA and CLI helpers).
func (c *Client) ProxyHTTP(ctx context.Context, req protocol.PortHTTPProxyRequest) (protocol.PortHTTPProxyResponse, error) {
	var out protocol.PortHTTPProxyResponse
	return out, c.Call(ctx, protocol.MethodPortHTTPProxy, req, &out)
}

// StartLocalForward listens on 127.0.0.1:0 (or localPort when > 0) and tunnels
// every accepted TCP connection over E2EE OpProxy* binary frames to forwardID
// on the connected daemon.
func (c *Client) StartLocalForward(ctx context.Context, forwardID string, localPort int) (addr string, closeFn func(), err error) {
	bind := "127.0.0.1:0"
	if localPort > 0 {
		bind = fmt.Sprintf("127.0.0.1:%d", localPort)
	}
	ln, err := net.Listen("tcp", bind)
	if err != nil {
		return "", nil, err
	}
	fctx, cancel := context.WithCancel(ctx)
	var idsMu sync.Mutex
	ids := map[uint32]struct{}{}
	stop := func() {
		cancel()
		_ = ln.Close()
		idsMu.Lock()
		toDrop := make([]uint32, 0, len(ids))
		for id := range ids {
			toDrop = append(toDrop, id)
		}
		clear(ids)
		idsMu.Unlock()
		for _, id := range toDrop {
			c.dropProxyConn(id)
		}
	}
	go func() {
		defer stop()
		for {
			conn, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			streamID := nextProxyStream.Add(1)
			st := newClientProxyStream(conn, func() {
				idsMu.Lock()
				delete(ids, streamID)
				idsMu.Unlock()
				c.dropProxyConn(streamID)
			})
			c.mu.Lock()
			if c.proxyConns == nil {
				c.proxyConns = map[uint32]*clientProxyStream{}
			}
			c.proxyConns[streamID] = st
			c.mu.Unlock()
			idsMu.Lock()
			ids[streamID] = struct{}{}
			idsMu.Unlock()

			if err := c.writeBinary(protocol.EncodeProxyFrame(protocol.OpProxyOpen, streamID, []byte(forwardID))); err != nil {
				idsMu.Lock()
				delete(ids, streamID)
				idsMu.Unlock()
				c.dropProxyConn(streamID)
				continue
			}
			go func(id uint32, tc net.Conn) {
				defer func() {
					idsMu.Lock()
					delete(ids, id)
					idsMu.Unlock()
					c.dropProxyConn(id)
					_ = c.writeBinary(protocol.EncodeProxyFrame(protocol.OpProxyClose, id, nil))
				}()
				buf := make([]byte, protocol.ProxyMaxChunkBytes)
				for {
					select {
					case <-fctx.Done():
						return
					default:
					}
					n, rerr := tc.Read(buf)
					if n > 0 {
						chunk := make([]byte, n)
						copy(chunk, buf[:n])
						if serr := c.writeBinary(protocol.EncodeProxyFrame(protocol.OpProxyData, id, chunk)); serr != nil {
							return
						}
					}
					if rerr != nil {
						return
					}
				}
			}(streamID, conn)
		}
	}()
	return ln.Addr().String(), stop, nil
}

func (c *Client) dropProxyConn(streamID uint32) {
	c.mu.Lock()
	st := c.proxyConns[streamID]
	delete(c.proxyConns, streamID)
	c.mu.Unlock()
	if st != nil {
		st.stop()
	}
}

func (c *Client) handleProxyBinary(op byte, body []byte) {
	streamID, payload, err := protocol.DecodeProxyFrame(body)
	if err != nil {
		return
	}
	switch op {
	case protocol.OpProxyData:
		c.mu.Lock()
		st := c.proxyConns[streamID]
		c.mu.Unlock()
		if st != nil && len(payload) > 0 {
			cp := make([]byte, len(payload))
			copy(cp, payload)
			if !st.enqueue(cp) {
				c.dropProxyConn(streamID)
				_ = c.writeBinary(protocol.EncodeProxyFrame(protocol.OpProxyClose, streamID, nil))
			}
		}
	case protocol.OpProxyClose:
		c.mu.Lock()
		st := c.proxyConns[streamID]
		delete(c.proxyConns, streamID)
		c.mu.Unlock()
		if st != nil {
			st.closeGraceful()
		}
	case protocol.OpProxyError:
		c.dropProxyConn(streamID)
	}
}
