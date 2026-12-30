package skydive

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	wsGUID          = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	wsMaxFrameBytes = 16 << 20 // 16 MiB max inbound frame/message

	wsOpContinuation = 0x0
	wsOpText         = 0x1
	wsOpBinary       = 0x2
	wsOpClose        = 0x8
	wsOpPing         = 0x9
	wsOpPong         = 0xA
)

// liveWSConn is a minimal, zero-dependency RFC 6455 WebSocket client supporting ws:// and wss://,
// HTTP/HTTPS environment proxy CONNECT tunneling, concurrent masked writes, fragmented text/binary
// frame reassembly (Gemini Live sends JSON over binary frames as well as text frames), and ping/pong.
type liveWSConn struct {
	conn net.Conn
	rd   *bufio.Reader

	writeMu sync.Mutex
	closeMu sync.Once
	closed  chan struct{}
}

func dialLiveWS(ctx context.Context, rawURL string, headers http.Header) (*liveWSConn, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("invalid websocket URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	var useTLS bool
	var defaultPort string
	switch scheme {
	case "ws", "http":
		useTLS = false
		defaultPort = "80"
	case "wss", "https":
		useTLS = true
		defaultPort = "443"
	default:
		return nil, fmt.Errorf("unsupported websocket scheme %q", u.Scheme)
	}

	host := u.Hostname()
	if host == "" {
		return nil, errors.New("websocket URL missing host")
	}
	port := u.Port()
	if port == "" {
		port = defaultPort
	}
	targetAddr := net.JoinHostPort(host, port)

	rawConn, err := dialWithEnvProxy(ctx, targetAddr, useTLS)
	if err != nil {
		return nil, err
	}

	var netConn net.Conn = rawConn
	if useTLS {
		tlsConn := tls.Client(rawConn, &tls.Config{
			ServerName: host,
			MinVersion: tls.VersionTLS12,
		})
		if deadline, ok := ctx.Deadline(); ok {
			_ = tlsConn.SetDeadline(deadline)
		} else {
			_ = tlsConn.SetDeadline(time.Now().Add(20 * time.Second))
		}
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = rawConn.Close()
			return nil, fmt.Errorf("websocket TLS handshake failed: %w", err)
		}
		_ = tlsConn.SetDeadline(time.Time{})
		netConn = tlsConn
	}

	var keyBytes [16]byte
	if _, err := rand.Read(keyBytes[:]); err != nil {
		_ = netConn.Close()
		return nil, err
	}
	wsKey := base64.StdEncoding.EncodeToString(keyBytes[:])

	reqPath := u.RequestURI()
	if reqPath == "" {
		reqPath = "/"
	}
	hostHdr := u.Host
	if hostHdr == "" {
		hostHdr = host
	}

	var reqBuf bytes.Buffer
	fmt.Fprintf(&reqBuf, "GET %s HTTP/1.1\r\n", reqPath)
	fmt.Fprintf(&reqBuf, "Host: %s\r\n", hostHdr)
	reqBuf.WriteString("Upgrade: websocket\r\n")
	reqBuf.WriteString("Connection: Upgrade\r\n")
	fmt.Fprintf(&reqBuf, "Sec-WebSocket-Key: %s\r\n", wsKey)
	reqBuf.WriteString("Sec-WebSocket-Version: 13\r\n")
	for k, vals := range headers {
		low := strings.ToLower(k)
		if low == "host" || low == "upgrade" || low == "connection" || strings.HasPrefix(low, "sec-websocket-") {
			continue
		}
		for _, v := range vals {
			fmt.Fprintf(&reqBuf, "%s: %s\r\n", k, v)
		}
	}
	reqBuf.WriteString("\r\n")

	if deadline, ok := ctx.Deadline(); ok {
		_ = netConn.SetDeadline(deadline)
	} else {
		_ = netConn.SetDeadline(time.Now().Add(20 * time.Second))
	}
	if _, err := netConn.Write(reqBuf.Bytes()); err != nil {
		_ = netConn.Close()
		return nil, fmt.Errorf("websocket upgrade write failed: %w", err)
	}

	br := bufio.NewReaderSize(netConn, 64*1024)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet, URL: u})
	if err != nil {
		_ = netConn.Close()
		return nil, fmt.Errorf("websocket upgrade read failed: %w", err)
	}
	_ = netConn.SetDeadline(time.Time{})

	if resp.StatusCode != http.StatusSwitchingProtocols {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		_ = netConn.Close()
		msg := strings.TrimSpace(string(body))
		if msg == "" {
			msg = resp.Status
		}
		return nil, fmt.Errorf("websocket handshake HTTP %d: %s", resp.StatusCode, msg)
	}

	acceptWant := computeWSAccept(wsKey)
	if got := strings.TrimSpace(resp.Header.Get("Sec-WebSocket-Accept")); got != acceptWant {
		_ = netConn.Close()
		return nil, fmt.Errorf("websocket Sec-WebSocket-Accept mismatch")
	}

	return &liveWSConn{
		conn:   netConn,
		rd:     br,
		closed: make(chan struct{}),
	}, nil
}

func computeWSAccept(key string) string {
	h := sha1.New()
	_, _ = io.WriteString(h, key)
	_, _ = io.WriteString(h, wsGUID)
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

func dialWithEnvProxy(ctx context.Context, targetAddr string, useTLS bool) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	probeScheme := "http"
	if useTLS {
		probeScheme = "https"
	}
	probeReq, err := http.NewRequest(http.MethodGet, probeScheme+"://"+targetAddr+"/", nil)
	if err == nil {
		if proxyURL, perr := http.ProxyFromEnvironment(probeReq); perr == nil && proxyURL != nil && proxyURL.Host != "" {
			// Never proxy loopback destinations through an external HTTP proxy.
			hostOnly, _, _ := net.SplitHostPort(targetAddr)
			if ip := net.ParseIP(hostOnly); (ip == nil || !ip.IsLoopback()) && !strings.EqualFold(hostOnly, "localhost") {
				proxyAddr := proxyURL.Host
				if proxyURL.Port() == "" {
					if strings.EqualFold(proxyURL.Scheme, "https") {
						proxyAddr = net.JoinHostPort(proxyURL.Hostname(), "443")
					} else {
						proxyAddr = net.JoinHostPort(proxyURL.Hostname(), "80")
					}
				}
				pConn, derr := dialer.DialContext(ctx, "tcp", proxyAddr)
				if derr != nil {
					return nil, fmt.Errorf("proxy dial %s failed: %w", proxyAddr, derr)
				}
				if strings.EqualFold(proxyURL.Scheme, "https") {
					tConn := tls.Client(pConn, &tls.Config{ServerName: proxyURL.Hostname(), MinVersion: tls.VersionTLS12})
					if herr := tConn.HandshakeContext(ctx); herr != nil {
						_ = pConn.Close()
						return nil, fmt.Errorf("proxy TLS handshake failed: %w", herr)
					}
					pConn = tConn
				}
				var connectReq bytes.Buffer
				fmt.Fprintf(&connectReq, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n", targetAddr, targetAddr)
				if proxyURL.User != nil {
					cred := base64.StdEncoding.EncodeToString([]byte(proxyURL.User.String()))
					fmt.Fprintf(&connectReq, "Proxy-Authorization: Basic %s\r\n", cred)
				}
				connectReq.WriteString("\r\n")
				_ = pConn.SetDeadline(time.Now().Add(15 * time.Second))
				if _, werr := pConn.Write(connectReq.Bytes()); werr != nil {
					_ = pConn.Close()
					return nil, fmt.Errorf("proxy CONNECT write failed: %w", werr)
				}
				pbr := bufio.NewReader(pConn)
				cResp, rerr := http.ReadResponse(pbr, &http.Request{Method: http.MethodConnect})
				_ = pConn.SetDeadline(time.Time{})
				if rerr != nil {
					_ = pConn.Close()
					return nil, fmt.Errorf("proxy CONNECT read failed: %w", rerr)
				}
				if cResp.StatusCode != http.StatusOK {
					_ = pConn.Close()
					return nil, fmt.Errorf("proxy CONNECT %s returned HTTP %d", targetAddr, cResp.StatusCode)
				}
				if pbr.Buffered() > 0 {
					extra, _ := pbr.Peek(pbr.Buffered())
					return &prefixedNetConn{Conn: pConn, prefix: bytes.Clone(extra)}, nil
				}
				return pConn, nil
			}
		}
	}
	return dialer.DialContext(ctx, "tcp", targetAddr)
}

type prefixedNetConn struct {
	net.Conn
	prefix []byte
}

func (c *prefixedNetConn) Read(p []byte) (int, error) {
	if len(c.prefix) > 0 {
		n := copy(p, c.prefix)
		c.prefix = c.prefix[n:]
		return n, nil
	}
	return c.Conn.Read(p)
}

func (w *liveWSConn) WriteJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return w.writeFrame(wsOpText, b)
}

func (w *liveWSConn) WriteText(b []byte) error {
	return w.writeFrame(wsOpText, b)
}

func (w *liveWSConn) writeFrame(opcode byte, payload []byte) error {
	select {
	case <-w.closed:
		return net.ErrClosed
	default:
	}

	w.writeMu.Lock()
	defer w.writeMu.Unlock()

	var hdr [14]byte
	hdr[0] = 0x80 | (opcode & 0x0F) // FIN = 1
	n := len(payload)
	hdrLen := 2
	switch {
	case n < 126:
		hdr[1] = 0x80 | byte(n) // MASK = 1
	case n <= 65535:
		hdr[1] = 0x80 | 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		hdrLen = 4
	default:
		hdr[1] = 0x80 | 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		hdrLen = 10
	}

	var maskKey [4]byte
	_, _ = rand.Read(maskKey[:])
	copy(hdr[hdrLen:hdrLen+4], maskKey[:])
	hdrLen += 4

	frame := make([]byte, hdrLen+n)
	copy(frame[:hdrLen], hdr[:hdrLen])
	for i := 0; i < n; i++ {
		frame[hdrLen+i] = payload[i] ^ maskKey[i&3]
	}

	_ = w.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	_, err := w.conn.Write(frame)
	_ = w.conn.SetWriteDeadline(time.Time{})
	return err
}

// ReadMessage reads the next complete text or binary WebSocket message (reassembling continuations
// and automatically answering Ping frames with Pong).
func (w *liveWSConn) ReadMessage() (opcode byte, data []byte, err error) {
	var msgBuf bytes.Buffer
	var msgOp byte
	inFragment := false

	for {
		var b2 [2]byte
		if _, err := io.ReadFull(w.rd, b2[:]); err != nil {
			return 0, nil, err
		}
		fin := (b2[0] & 0x80) != 0
		op := b2[0] & 0x0F
		masked := (b2[1] & 0x80) != 0
		length := uint64(b2[1] & 0x7F)

		switch length {
		case 126:
			var ext [2]byte
			if _, err := io.ReadFull(w.rd, ext[:]); err != nil {
				return 0, nil, err
			}
			length = uint64(binary.BigEndian.Uint16(ext[:]))
		case 127:
			var ext [8]byte
			if _, err := io.ReadFull(w.rd, ext[:]); err != nil {
				return 0, nil, err
			}
			length = binary.BigEndian.Uint64(ext[:])
		}
		if length > wsMaxFrameBytes || uint64(msgBuf.Len())+length > wsMaxFrameBytes {
			return 0, nil, fmt.Errorf("websocket frame exceeds %d bytes", wsMaxFrameBytes)
		}

		var maskKey [4]byte
		if masked {
			if _, err := io.ReadFull(w.rd, maskKey[:]); err != nil {
				return 0, nil, err
			}
		}

		payload := make([]byte, int(length))
		if length > 0 {
			if _, err := io.ReadFull(w.rd, payload); err != nil {
				return 0, nil, err
			}
			if masked {
				for i := range payload {
					payload[i] ^= maskKey[i&3]
				}
			}
		}

		switch op {
		case wsOpPing:
			_ = w.writeFrame(wsOpPong, payload)
			continue
		case wsOpPong:
			continue
		case wsOpClose:
			code := uint16(1000)
			reason := "server_closed"
			if len(payload) >= 2 {
				code = binary.BigEndian.Uint16(payload[:2])
				if len(payload) > 2 {
					reason = strings.TrimSpace(string(payload[2:]))
				}
			}
			_ = w.Close()
			if code == 1000 || code == 1001 {
				return wsOpClose, nil, io.EOF
			}
			return wsOpClose, nil, fmt.Errorf("websocket closed (%d: %s)", code, reason)
		case wsOpText, wsOpBinary:
			msgOp = op
			inFragment = !fin
			if fin && msgBuf.Len() == 0 {
				return op, payload, nil
			}
			msgBuf.Reset()
			_, _ = msgBuf.Write(payload)
			if fin {
				return msgOp, bytes.Clone(msgBuf.Bytes()), nil
			}
		case wsOpContinuation:
			if !inFragment {
				return 0, nil, errors.New("unexpected websocket continuation frame")
			}
			_, _ = msgBuf.Write(payload)
			if fin {
				inFragment = false
				return msgOp, bytes.Clone(msgBuf.Bytes()), nil
			}
		default:
			return 0, nil, fmt.Errorf("unsupported websocket opcode 0x%x", op)
		}
	}
}

func (w *liveWSConn) Close() error {
	var err error
	w.closeMu.Do(func() {
		// Best-effort close frame before closing TCP socket
		w.writeMu.Lock()
		var closeFrame = []byte{0x88, 0x82, 0x11, 0x22, 0x33, 0x44, 0x03 ^ 0x11, 0xE8 ^ 0x22} // masked 1000 normal closure
		_ = w.conn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
		_, _ = w.conn.Write(closeFrame)
		w.writeMu.Unlock()

		close(w.closed)
		err = w.conn.Close()
	})
	return err
}
