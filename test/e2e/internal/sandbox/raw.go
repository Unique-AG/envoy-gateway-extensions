package sandbox

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// RawRequest is an HTTP/1.1 request written byte for byte: the request target and the header names reach the gateway
// as given, which net/http would clean, canonicalise or refuse (a raw #, dot segments, a header name in another case).
type RawRequest struct {
	Method  string // default GET
	Host    string
	Target  string      // the request target exactly as sent, for example /a/../b;c#d
	Headers [][2]string // name and value, written in order; a name may repeat
	Timeout time.Duration
}

// DoRaw sends req on a connection of its own over the suite's dial path and TLS roots, and reads the answer.
func (e *Env) DoRaw(ctx context.Context, req RawRequest) (Response, error) {
	if req.Method == "" {
		req.Method = http.MethodGet
	}
	if req.Timeout == 0 {
		req.Timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, req.Timeout)
	defer cancel()
	addr := e.Path.Addr
	if addr == "" {
		addr = net.JoinHostPort(req.Host, strconv.Itoa(e.Cfg.Port))
	}
	raw, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return Response{}, fmt.Errorf("dialling %s: %w", addr, err)
	}
	conn := tls.Client(raw, &tls.Config{RootCAs: e.Roots, ServerName: req.Host, MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}})
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if _, err := io.WriteString(conn, rawBytes(req)); err != nil {
		return Response{}, fmt.Errorf("writing %s %s: %w", req.Method, req.Target, err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: req.Method})
	if err != nil {
		return Response{}, fmt.Errorf("reading the answer to %s %s: %w", req.Method, req.Target, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return Response{}, fmt.Errorf("reading the body of %s %s: %w", req.Method, req.Target, err)
	}
	return Response{Status: resp.StatusCode, Header: resp.Header, Body: body}, nil
}

// rawBytes is the request as it goes on the wire; the connection closes after the answer.
func rawBytes(req RawRequest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s HTTP/1.1\r\nHost: %s\r\n", req.Method, req.Target, req.Host)
	for _, h := range req.Headers {
		fmt.Fprintf(&b, "%s: %s\r\n", h[0], h[1])
	}
	b.WriteString("Connection: close\r\n\r\n")
	return b.String()
}
