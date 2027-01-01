package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	// MaxScannerBufferBytes is the maximum single NDJSON message size (4 MiB)
	// so large tool outputs and diffs do not trip bufio.Scanner limits.
	MaxScannerBufferBytes = 4 * 1024 * 1024
	maxStderrCaptureBytes = 64 * 1024
)

// RPCError represents a JSON-RPC 2.0 error object returned by the ACP server.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return ""
	}
	if len(e.Data) > 0 && string(e.Data) != "null" {
		return fmt.Sprintf("rpc error %d: %s (%s)", e.Code, e.Message, string(e.Data))
	}
	return fmt.Sprintf("rpc error %d: %s", e.Code, e.Message)
}

// ClientHandlers defines callbacks invoked by ACPClient for server-initiated traffic.
type ClientHandlers struct {
	OnNotification func(method string, params json.RawMessage)
	OnRequest      func(id json.RawMessage, method string, params json.RawMessage)
	OnClose        func(err error)
}

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type rpcResponse struct {
	result json.RawMessage
	err    error
}

// ACPClient implements a concurrent-safe JSON-RPC 2.0 NDJSON client over stdio pipes.
type ACPClient struct {
	stdin    io.WriteCloser
	stdout   io.Reader
	stderr   io.Reader
	handlers ClientHandlers

	nextID atomic.Int64

	writeMu sync.Mutex

	pendingMu sync.Mutex
	pending   map[string]chan rpcResponse

	stderrMu  sync.Mutex
	stderrBuf bytes.Buffer

	done      chan struct{}
	closeOnce sync.Once

	errMu   sync.Mutex
	readErr error
	wg      sync.WaitGroup
}

// NewACPClient creates and starts a JSON-RPC 2.0 NDJSON client over stdin/stdout/stderr.
func NewACPClient(stdin io.WriteCloser, stdout io.Reader, stderr io.Reader, handlers ClientHandlers) *ACPClient {
	c := &ACPClient{
		stdin:    stdin,
		stdout:   stdout,
		stderr:   stderr,
		handlers: handlers,
		pending:  make(map[string]chan rpcResponse),
		done:     make(chan struct{}),
	}
	c.wg.Add(1)
	go c.readLoop()
	if stderr != nil {
		c.wg.Add(1)
		go c.stderrLoop()
	}
	return c
}

// Call sends a JSON-RPC 2.0 request and waits for the matching response, context cancellation,
// or transport closure.
func (c *ACPClient) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	idNum := c.nextID.Add(1)
	idRaw := json.RawMessage(strconv.FormatInt(idNum, 10))
	key := canonicalIDKey(idRaw)

	respCh := make(chan rpcResponse, 1)
	c.pendingMu.Lock()
	select {
	case <-c.done:
		c.pendingMu.Unlock()
		return nil, c.closedErr()
	default:
	}
	c.pending[key] = respCh
	c.pendingMu.Unlock()

	defer func() {
		c.pendingMu.Lock()
		delete(c.pending, key)
		c.pendingMu.Unlock()
	}()

	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      idNum,
		"method":  method,
	}
	if params != nil {
		req["params"] = params
	}
	if err := c.writeJSON(req); err != nil {
		return nil, fmt.Errorf("write rpc request %s: %w", method, err)
	}

	select {
	case resp := <-respCh:
		return resp.result, resp.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.done:
		select {
		case resp := <-respCh:
			return resp.result, resp.err
		default:
			return nil, c.closedErr()
		}
	}
}

// Notify sends a JSON-RPC 2.0 notification (no id, no response expected).
func (c *ACPClient) Notify(method string, params any) error {
	msg := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
	}
	if params != nil {
		msg["params"] = params
	}
	if err := c.writeJSON(msg); err != nil {
		return fmt.Errorf("write rpc notification %s: %w", method, err)
	}
	return nil
}

// ReplyResult sends a JSON-RPC 2.0 success response to a server-initiated request.
func (c *ACPClient) ReplyResult(id json.RawMessage, result any) error {
	if len(bytes.TrimSpace(id)) == 0 {
		return fmt.Errorf("%w: reply id cannot be empty", ErrInvalidInput)
	}
	if result == nil {
		result = map[string]any{}
	}
	msg := struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  any             `json:"result"`
	}{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	}
	if err := c.writeJSON(msg); err != nil {
		return fmt.Errorf("write rpc reply result: %w", err)
	}
	return nil
}

// ReplyError sends a JSON-RPC 2.0 error response to a server-initiated request.
func (c *ACPClient) ReplyError(id json.RawMessage, code int, msg string) error {
	if len(bytes.TrimSpace(id)) == 0 {
		return fmt.Errorf("%w: reply id cannot be empty", ErrInvalidInput)
	}
	payload := struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   *RPCError       `json:"error"`
	}{
		JSONRPC: "2.0",
		ID:      id,
		Error: &RPCError{
			Code:    code,
			Message: msg,
		},
	}
	if err := c.writeJSON(payload); err != nil {
		return fmt.Errorf("write rpc reply error: %w", err)
	}
	return nil
}

// Stderr returns the captured stderr output from the child process (capped at 64 KiB).
func (c *ACPClient) Stderr() string {
	c.stderrMu.Lock()
	defer c.stderrMu.Unlock()
	return strings.TrimSpace(c.stderrBuf.String())
}

// Done returns a channel that is closed once the stdout reader loop terminates.
func (c *ACPClient) Done() <-chan struct{} {
	return c.done
}

// Err returns the terminal read error, if any, after Done() closes.
func (c *ACPClient) Err() error {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	return c.readErr
}

// Close closes the stdin pipe to signal EOF to the ACP server.
func (c *ACPClient) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.writeMu.Lock()
		if c.stdin != nil {
			err = c.stdin.Close()
		}
		c.writeMu.Unlock()
	})
	return err
}

// Wait blocks until all background reader goroutines have exited.
func (c *ACPClient) Wait() {
	c.wg.Wait()
}

func (c *ACPClient) writeJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.stdin == nil {
		return io.ErrClosedPipe
	}
	_, err = c.stdin.Write(data)
	return err
}

func (c *ACPClient) readLoop() {
	defer c.wg.Done()

	var termErr error
	if c.stdout != nil {
		scanner := bufio.NewScanner(c.stdout)
		scanner.Buffer(make([]byte, 64*1024), MaxScannerBufferBytes)
		for scanner.Scan() {
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 {
				continue
			}
			// Ignore non-JSON diagnostic lines some CLIs emit on stdout before JSON-RPC frames.
			if line[0] != '{' {
				c.appendStderr(string(line) + "\n")
				continue
			}
			var env rpcEnvelope
			if err := json.Unmarshal(line, &env); err != nil {
				c.appendStderr(string(line) + "\n")
				continue
			}
			c.dispatch(env)
		}
		if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
			termErr = err
		}
	}

	c.errMu.Lock()
	c.readErr = termErr
	c.errMu.Unlock()

	close(c.done)

	failErr := c.closedErr()
	c.pendingMu.Lock()
	for k, ch := range c.pending {
		ch <- rpcResponse{err: failErr}
		delete(c.pending, k)
	}
	c.pendingMu.Unlock()

	if c.handlers.OnClose != nil {
		c.handlers.OnClose(termErr)
	}
}

func (c *ACPClient) dispatch(env rpcEnvelope) {
	hasMethod := env.Method != ""
	hasID := len(bytes.TrimSpace(env.ID)) > 0 && string(bytes.TrimSpace(env.ID)) != "null"

	if hasMethod && hasID {
		// Server-initiated RPC request (e.g. session/request_permission, elicitation/create).
		if c.handlers.OnRequest != nil {
			idCopy := append(json.RawMessage(nil), env.ID...)
			paramsCopy := append(json.RawMessage(nil), env.Params...)
			c.handlers.OnRequest(idCopy, env.Method, paramsCopy)
		} else {
			_ = c.ReplyError(env.ID, -32601, "method not handled")
		}
		return
	}

	if hasMethod {
		// Server-initiated notification (e.g. session/update).
		if c.handlers.OnNotification != nil {
			paramsCopy := append(json.RawMessage(nil), env.Params...)
			c.handlers.OnNotification(env.Method, paramsCopy)
		}
		return
	}

	if hasID {
		// Response to one of our outbound Call requests.
		key := canonicalIDKey(env.ID)
		c.pendingMu.Lock()
		ch, ok := c.pending[key]
		if ok {
			delete(c.pending, key)
		}
		c.pendingMu.Unlock()
		if ok {
			if env.Error != nil {
				ch <- rpcResponse{err: env.Error}
			} else {
				resCopy := append(json.RawMessage(nil), env.Result...)
				ch <- rpcResponse{result: resCopy}
			}
		}
	}
}

func (c *ACPClient) stderrLoop() {
	defer c.wg.Done()
	buf := make([]byte, 4096)
	for {
		n, err := c.stderr.Read(buf)
		if n > 0 {
			c.appendStderr(string(buf[:n]))
		}
		if err != nil {
			return
		}
	}
}

func (c *ACPClient) appendStderr(chunk string) {
	c.stderrMu.Lock()
	defer c.stderrMu.Unlock()
	c.stderrBuf.WriteString(chunk)
	if c.stderrBuf.Len() > maxStderrCaptureBytes {
		excess := c.stderrBuf.Len() - maxStderrCaptureBytes
		c.stderrBuf.Next(excess)
	}
}

func (c *ACPClient) closedErr() error {
	c.errMu.Lock()
	err := c.readErr
	c.errMu.Unlock()
	if err != nil {
		return fmt.Errorf("acp transport closed: %w", err)
	}
	return errors.New("acp transport closed")
}

func canonicalIDKey(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	var str string
	if err := json.Unmarshal(trimmed, &str); err == nil {
		return "s:" + str
	}
	var num int64
	if err := json.Unmarshal(trimmed, &num); err == nil {
		return "i:" + strconv.FormatInt(num, 10)
	}
	return "r:" + string(trimmed)
}
