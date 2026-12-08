package codeintel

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
)

// maxMessageBytes bounds one message a server sends. Answers are far smaller;
// the cap stops a broken server from filling memory.
const maxMessageBytes = 64 << 20

// maxHeaderBytes bounds one header line.
const maxHeaderBytes = 1024

// errClosed is a call on a connection whose server has gone.
var errClosed = errors.New("the language server has stopped")

// rpcError is a JSON-RPC error object.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string {
	return fmt.Sprintf("language server error %d: %s", e.Code, e.Message)
}

const (
	codeMethodNotFound   = -32601
	codeRequestCancelled = -32800
)

// message is any JSON-RPC message, as read.
type message struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id,omitempty"`
	Method  string           `json:"method,omitempty"`
	Params  json.RawMessage  `json:"params,omitempty"`
	Result  json.RawMessage  `json:"result,omitempty"`
	Error   *rpcError        `json:"error,omitempty"`
}

// handler answers what the server sends: a request (with an id) gets the
// result or error the handler returns, a notification only runs it.
type handler func(method string, params json.RawMessage) (any, *rpcError)

// conn is a JSON-RPC 2.0 connection over a language server's stdio, framed
// with Content-Length headers as LSP requires.
type conn struct {
	w      io.Writer
	handle handler

	writeMu sync.Mutex
	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan message
	closed  bool
	err     error
	done    chan struct{}
}

func newConn(r io.Reader, w io.Writer, handle handler) *conn {
	c := &conn{w: w, handle: handle, pending: map[int64]chan message{}, done: make(chan struct{})}
	go c.read(bufio.NewReader(r))
	return c
}

// Done is closed when the server's output ends.
func (c *conn) Done() <-chan struct{} { return c.done }

// Call sends a request and decodes its result into result, which may be nil.
// When ctx ends first the request is cancelled with $/cancelRequest.
func (c *conn) Call(ctx context.Context, method string, params, result any) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errClosed
	}
	c.nextID++
	id := c.nextID
	reply := make(chan message, 1)
	c.pending[id] = reply
	c.mu.Unlock()
	forget := func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}
	if err := c.sendCtx(ctx, map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		forget()
		if ctx.Err() != nil {
			// The request may be on its way still.
			go func() { _ = c.Notify("$/cancelRequest", map[string]any{"id": id}) }()
		}
		return err
	}
	select {
	case msg := <-reply:
		if msg.Error != nil {
			return msg.Error
		}
		if result == nil || len(msg.Result) == 0 {
			return nil
		}
		return json.Unmarshal(msg.Result, result)
	case <-c.done:
		forget()
		return errClosed
	case <-ctx.Done():
		forget()
		// A server that does not read its input must not hold this up.
		go func() { _ = c.Notify("$/cancelRequest", map[string]any{"id": id}) }()
		return ctx.Err()
	}
}

// Notify sends a notification.
func (c *conn) Notify(method string, params any) error {
	return c.send(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// NotifyCtx sends a notification, giving up when ctx ends first.
func (c *conn) NotifyCtx(ctx context.Context, method string, params any) error {
	return c.sendCtx(ctx, map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// sendCtx sends msg, giving up when ctx ends or the server stops first. A
// write a server does not read blocks: the message then goes on being
// written in the background, still in order, until the server reads it or
// stops, and the caller holds no lock meanwhile.
func (c *conn) sendCtx(ctx context.Context, msg any) error {
	sent := make(chan error, 1)
	go func() { sent <- c.send(msg) }()
	select {
	case err := <-sent:
		return err
	case <-ctx.Done():
		select {
		case err := <-sent:
			return err
		default:
		}
		return ctx.Err()
	case <-c.done:
		return errClosed
	}
}

func (c *conn) send(msg any) error {
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return writeFrame(c.w, body)
}

func writeFrame(w io.Writer, body []byte) error {
	var buf bytes.Buffer
	buf.Grow(len(body) + 32)
	buf.WriteString("Content-Length: ")
	buf.WriteString(strconv.Itoa(len(body)))
	buf.WriteString("\r\n\r\n")
	buf.Write(body)
	_, err := w.Write(buf.Bytes())
	return err
}

// readFrame reads one message body. Headers other than Content-Length are
// ignored, as LSP allows.
func readFrame(r *bufio.Reader) ([]byte, error) {
	length := -1
	for {
		// ReadSlice stops at the reader's buffer, which bounds a header
		// line however long a broken server makes it.
		raw, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) || len(raw) > maxHeaderBytes {
			return nil, errors.New("header line too long")
		}
		if err != nil {
			return nil, err
		}
		line := strings.TrimRight(string(raw), "\r\n")
		if line == "" {
			if length < 0 {
				// A blank line before any header: skip it.
				continue
			}
			break
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			return nil, fmt.Errorf("malformed header %q", line)
		}
		if strings.EqualFold(strings.TrimSpace(name), "Content-Length") {
			n, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || n < 0 {
				return nil, fmt.Errorf("bad Content-Length %q", value)
			}
			if n > maxMessageBytes {
				return nil, fmt.Errorf("message of %d bytes is too large", n)
			}
			length = n
		}
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}

func (c *conn) read(r *bufio.Reader) {
	var err error
	defer func() {
		c.mu.Lock()
		c.closed = true
		c.err = err
		c.mu.Unlock()
		close(c.done)
	}()
	for {
		var body []byte
		body, err = readFrame(r)
		if err != nil {
			return
		}
		var msg message
		if json.Unmarshal(body, &msg) != nil {
			continue
		}
		switch {
		case msg.Method != "" && msg.ID != nil:
			// The handler may block (it never should for long), so a slow
			// answer does not stop the replies the client waits for.
			go c.answer(*msg.ID, msg.Method, msg.Params)
		case msg.Method != "":
			if c.handle != nil {
				_, _ = c.handle(msg.Method, msg.Params)
			}
		case msg.ID != nil:
			id, perr := strconv.ParseInt(string(*msg.ID), 10, 64)
			if perr != nil {
				continue
			}
			c.mu.Lock()
			reply := c.pending[id]
			delete(c.pending, id)
			c.mu.Unlock()
			if reply != nil {
				reply <- msg
			}
		}
	}
}

func (c *conn) answer(id json.RawMessage, method string, params json.RawMessage) {
	var result any
	var rerr *rpcError
	if c.handle != nil {
		result, rerr = c.handle(method, params)
	} else {
		rerr = &rpcError{Code: codeMethodNotFound, Message: "method not found: " + method}
	}
	reply := map[string]any{"jsonrpc": "2.0", "id": id}
	if rerr != nil {
		reply["error"] = rerr
	} else {
		reply["result"] = result
	}
	_ = c.send(reply)
}
