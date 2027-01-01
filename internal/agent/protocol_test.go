package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestACPClientRoundtripAndBidirectionalRPC(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	errR, errW := io.Pipe()

	var (
		mu            sync.Mutex
		notifications []string
		serverReqSeen = make(chan string, 4)
		replyReceived = make(chan map[string]any, 4)
		errReplySeen  = make(chan map[string]any, 4)
		largeText     = strings.Repeat("x", 600*1024) // > 64 KiB default bufio.Scanner limit
		serverDone    = make(chan struct{})
	)

	var client *ACPClient
	client = NewACPClient(c2sW, s2cR, errR, ClientHandlers{
		OnNotification: func(method string, params json.RawMessage) {
			mu.Lock()
			notifications = append(notifications, method)
			mu.Unlock()
		},
		OnRequest: func(id json.RawMessage, method string, params json.RawMessage) {
			serverReqSeen <- method
			switch method {
			case "session/request_permission":
				_ = client.ReplyResult(id, map[string]any{
					"outcome": map[string]any{"outcome": "selected", "optionId": "allow_once"},
				})
			case "elicitation/create":
				_ = client.ReplyResult(id, map[string]any{
					"action":  "accept",
					"content": map[string]any{"env": "staging"},
				})
			default:
				_ = client.ReplyError(id, -32601, "unsupported")
			}
		},
	})

	// Fake server goroutine.
	go func() {
		defer close(serverDone)
		defer s2cW.Close()

		var writeMu sync.Mutex
		writeLine := func(v any) {
			b, _ := json.Marshal(v)
			writeMu.Lock()
			_, _ = s2cW.Write(append(b, '\n'))
			writeMu.Unlock()
		}

		// Emit a non-JSON diagnostic line first; client should ignore & capture in stderr.
		writeMu.Lock()
		_, _ = s2cW.Write([]byte("debug: booting acp server\n"))
		writeMu.Unlock()
		_, _ = errW.Write([]byte("stderr diagnostic line\n"))

		var srvWG sync.WaitGroup
		defer srvWG.Wait()

		scanner := bufio.NewScanner(c2sR)
		scanner.Buffer(make([]byte, 64*1024), MaxScannerBufferBytes)
		for scanner.Scan() {
			var msg map[string]any
			if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
				continue
			}
			method, _ := msg["method"].(string)
			if method == "" {
				// Reply to a server->client request.
				if msg["error"] != nil {
					errReplySeen <- msg
				} else {
					replyReceived <- msg
				}
				continue
			}
			switch method {
			case "initialize":
				writeLine(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg["id"],
					"result": map[string]any{
						"protocolVersion": 1,
						"largeBlob":       largeText,
					},
				})
			case "fail/method":
				writeLine(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg["id"],
					"error": map[string]any{
						"code":    -32001,
						"message": "boom",
					},
				})
			case "trigger/bidirectional":
				reqID := msg["id"]
				srvWG.Add(1)
				go func() {
					defer srvWG.Done()
					// Send notification + two server->client requests (string and int IDs) + unknown method.
					writeLine(map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params":  map[string]any{"sessionUpdate": "agent_message_chunk"},
					})
					writeLine(map[string]any{
						"jsonrpc": "2.0",
						"id":      "perm-str-1",
						"method":  "session/request_permission",
						"params":  map[string]any{"summary": "run test"},
					})
					writeLine(map[string]any{
						"jsonrpc": "2.0",
						"id":      42,
						"method":  "elicitation/create",
						"params":  map[string]any{"message": "pick env"},
					})
					writeLine(map[string]any{
						"jsonrpc": "2.0",
						"id":      99,
						"method":  "unknown/method",
						"params":  map[string]any{},
					})
					writeLine(map[string]any{
						"jsonrpc": "2.0",
						"id":      reqID,
						"result":  map[string]any{"ok": true},
					})
				}()
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Initialize with large (>512 KiB) JSON response line.
	res, err := client.Call(ctx, "initialize", map[string]any{"protocolVersion": 1})
	if err != nil {
		t.Fatalf("initialize Call failed: %v", err)
	}
	var initObj map[string]any
	if err := json.Unmarshal(res, &initObj); err != nil {
		t.Fatalf("unmarshal init result: %v", err)
	}
	if blob, _ := initObj["largeBlob"].(string); len(blob) != len(largeText) {
		t.Fatalf("largeBlob len = %d, want %d", len(blob), len(largeText))
	}

	// 2. RPCError propagation.
	_, err = client.Call(ctx, "fail/method", nil)
	var rpcErr *RPCError
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32001 || rpcErr.Message != "boom" {
		t.Fatalf("expected RPCError(-32001, boom), got %v", err)
	}

	// 3. Bidirectional notification + server requests + replies.
	if _, err := client.Call(ctx, "trigger/bidirectional", nil); err != nil {
		t.Fatalf("trigger/bidirectional failed: %v", err)
	}

	seenMethods := map[string]bool{}
	for i := 0; i < 3; i++ {
		select {
		case m := <-serverReqSeen:
			seenMethods[m] = true
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for server requests; seen=%v", seenMethods)
		}
	}
	if !seenMethods["session/request_permission"] || !seenMethods["elicitation/create"] || !seenMethods["unknown/method"] {
		t.Fatalf("unexpected server request methods: %v", seenMethods)
	}

	for i := 0; i < 2; i++ {
		select {
		case rep := <-replyReceived:
			if rep["result"] == nil {
				t.Fatalf("expected result in reply: %#v", rep)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for client->server ReplyResult")
		}
	}
	select {
	case rep := <-errReplySeen:
		if rep["error"] == nil {
			t.Fatalf("expected error in reply: %#v", rep)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for client->server ReplyError")
	}

	mu.Lock()
	notifCount := len(notifications)
	mu.Unlock()
	if notifCount != 1 || notifications[0] != "session/update" {
		t.Fatalf("notifications = %v, want [session/update]", notifications)
	}

	// Clean teardown.
	_ = client.Close()
	_ = errW.Close()
	<-serverDone
	client.Wait()

	stderr := client.Stderr()
	if !strings.Contains(stderr, "stderr diagnostic line") || !strings.Contains(stderr, "debug: booting acp server") {
		t.Fatalf("expected captured stderr + non-JSON stdout diagnostics, got %q", stderr)
	}
}

func TestACPClientCloseCancelsPendingCalls(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	client := NewACPClient(c2sW, s2cR, nil, ClientHandlers{})

	// Drain stdin so Call doesn't block writing.
	go func() {
		_, _ = io.Copy(io.Discard, c2sR)
	}()

	errCh := make(chan error, 1)
	go func() {
		_, err := client.Call(context.Background(), "never/replies", nil)
		errCh <- err
	}()

	time.Sleep(50 * time.Millisecond)
	_ = s2cW.Close()

	select {
	case err := <-errCh:
		if err == nil {
			t.Fatalf("expected error when transport closed")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("pending Call did not unblock on transport close")
	}

	_ = client.Close()
	_ = c2sR.Close()
	client.Wait()
}
