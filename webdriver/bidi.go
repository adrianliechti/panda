package webdriver

// WebDriver BiDi (https://w3c.github.io/webdriver-bidi/) over WebSocket.
//
// A BiDi-only client (Puppeteer with protocol "webDriverBiDi") connects to
// ws://host:port/session and creates its session with session.new; a
// classic client asks for the capability webSocketUrl: true and connects to
// the URL it gets back, ws://host:port/session/<id>. Both kinds of session
// are the same Session: browsing context ids are window handles, node
// shared ids are web element references.

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/adrianliechti/scout/internal/wire"
)

// BiDi error codes not shared with classic WebDriver.
const (
	errNoSuchHandle      = "no such handle"
	errNoSuchNode        = "no such node"
	errNoSuchScript      = "no such script"
	errNoSuchUserContext = "no such user context"
	errNoSuchIntercept   = "no such intercept"
	errNoSuchRequest     = "no such request"
	errNoSuchNetworkData = "no such network data"
	errUnavailableData   = "unavailable network data"
)

// bidiConn is one WebDriver BiDi WebSocket connection.
type bidiConn struct {
	srv    *Server
	ws     *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	ss      *Session // nil until session.new on a BiDi-only connection
	queue   [][]byte // outgoing messages, in order
	wake    chan struct{}
	closing bool
}

// serveBiDi upgrades a request for /session or /session/<id> to a BiDi
// connection. It reports whether the request was one.
func (s *Server) serveBiDi(w http.ResponseWriter, r *http.Request, parts []string) bool {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || len(parts) < 1 || len(parts) > 2 || parts[0] != "session" {
		return false
	}
	var ss *Session
	if len(parts) == 2 {
		ss = s.session(parts[1])
		if ss == nil || ss.bidi == nil {
			writeErr(w, errorf(errInvalidSessionID, "invalid session id (or the session was not created with webSocketUrl: true)"))
			return true
		}
	}
	// ServeHTTP has checked Host and Origin (allow-origin) already.
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return true
	}
	ws.SetReadLimit(256 << 20)
	ctx, cancel := context.WithCancel(context.Background())
	bc := &bidiConn{srv: s, ws: ws, ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1)}
	if ss != nil {
		bc.attach(ss)
	}
	go bc.writeLoop()
	bc.readLoop()
	return true
}

func (bc *bidiConn) session() *Session {
	bc.mu.Lock()
	defer bc.mu.Unlock()
	return bc.ss
}

func (bc *bidiConn) attach(ss *Session) {
	bc.mu.Lock()
	bc.ss = ss
	bc.mu.Unlock()
	ss.bidi.mu.Lock()
	ss.bidi.conns[bc] = true
	ss.bidi.mu.Unlock()
}

func (bc *bidiConn) readLoop() {
	defer bc.close()
	for {
		_, data, err := bc.ws.Read(bc.ctx)
		if err != nil {
			return
		}
		bc.handle(data)
	}
}

func (bc *bidiConn) writeLoop() {
	for {
		bc.mu.Lock()
		q := bc.queue
		bc.queue = nil
		closing := bc.closing
		bc.mu.Unlock()
		for _, m := range q {
			wctx, cancel := context.WithTimeout(bc.ctx, 30*time.Second)
			err := bc.ws.Write(wctx, websocket.MessageText, m)
			cancel()
			if err != nil {
				bc.cancel()
				return
			}
		}
		if closing {
			_ = bc.ws.Close(websocket.StatusNormalClosure, "")
			bc.cancel()
			return
		}
		select {
		case <-bc.wake:
		case <-bc.ctx.Done():
			return
		}
	}
}

// send queues a message; it never blocks (events come from page loops).
func (bc *bidiConn) send(msg any) {
	b, err := json.Marshal(msg, wire.Encode)
	if err != nil {
		bc.srv.log.Error("webdriver: bidi: encoding a message", "err", err)
		return
	}
	if t := bc.srv.opts.Trace; t != nil {
		t("->", b)
	}
	bc.mu.Lock()
	if !bc.closing {
		bc.queue = append(bc.queue, b)
	}
	bc.mu.Unlock()
	select {
	case bc.wake <- struct{}{}:
	default:
	}
}

// closeAfterFlush closes the connection once queued messages are sent.
func (bc *bidiConn) closeAfterFlush() {
	bc.mu.Lock()
	bc.closing = true
	bc.mu.Unlock()
	select {
	case bc.wake <- struct{}{}:
	default:
	}
}

func (bc *bidiConn) close() {
	bc.cancel()
	ss := bc.session()
	if ss == nil {
		return
	}
	ss.bidi.mu.Lock()
	delete(ss.bidi.conns, bc)
	left := len(ss.bidi.conns)
	ss.bidi.mu.Unlock()
	// A BiDi-only session ends with its connection.
	if left == 0 && ss.bidiOnly {
		bc.srv.endSession(ss)
	}
}

type bidiCommand struct {
	ID     *int64         `json:"id"`
	Method string         `json:"method"`
	Params jsontext.Value `json:"params"`
}

func (bc *bidiConn) fail(id *int64, err error) {
	var we *Error
	if !errors.As(err, &we) {
		we = errorf(errUnknown, "%v", err)
	}
	msg := map[string]any{"type": "error", "id": nil, "error": we.Code, "message": we.Message}
	if id != nil {
		msg["id"] = *id
	}
	if we.Stack != "" {
		msg["stacktrace"] = we.Stack
	}
	bc.send(msg)
}

func (bc *bidiConn) handle(data []byte) {
	if t := bc.srv.opts.Trace; t != nil {
		t("<-", data)
	}
	var cmd bidiCommand
	if err := json.Unmarshal(data, &cmd, wire.Decode); err != nil {
		bc.fail(nil, errorf(errInvalidArgument, "the message is not a JSON object"))
		return
	}
	if cmd.ID == nil || cmd.Method == "" || *cmd.ID < 0 {
		bc.fail(cmd.ID, errorf(errInvalidArgument, "a command needs an id and a method"))
		return
	}
	var params map[string]jsontext.Value
	if len(cmd.Params) == 0 || string(cmd.Params) == "null" {
		params = map[string]jsontext.Value{}
	} else if err := json.Unmarshal(cmd.Params, &params, wire.Decode); err != nil || params == nil {
		bc.fail(cmd.ID, errorf(errInvalidArgument, "params must be an object"))
		return
	}
	h := bidiHandlers[cmd.Method]
	if h == nil {
		bc.fail(cmd.ID, errorf(errUnknownCommand, "unknown command %s", cmd.Method))
		return
	}
	ss := bc.session()
	static := cmd.Method == "session.new" || cmd.Method == "session.status"
	if ss == nil && !static {
		bc.fail(cmd.ID, errorf(errInvalidSessionID, "no session: send session.new first"))
		return
	}
	if ss != nil && ss.isClosed() && !static {
		bc.fail(cmd.ID, errorf(errInvalidSessionID, "the session has ended"))
		return
	}
	id := *cmd.ID
	// Commands run concurrently: a script awaiting a promise must not hold
	// up the next command.
	go func() {
		res, err := bc.call(h, ss, &bidiRequest{conn: bc, method: cmd.Method, params: params})
		if err != nil {
			if errors.Is(err, errPromptOpened) {
				err = errorf(errUnexpectedAlertOpen, "unexpected alert open")
			}
			bc.fail(&id, err)
			return
		}
		if res == nil {
			res = map[string]any{}
		}
		bc.send(map[string]any{"type": "success", "id": id, "result": res})
		if cmd.Method == "session.end" || cmd.Method == "browser.close" {
			bc.srv.endSession(ss) // after the response is queued: it closes the connection
		}
	}()
}

func (bc *bidiConn) call(h bidiHandler, ss *Session, r *bidiRequest) (res any, err error) {
	defer func() {
		if p := recover(); p != nil {
			bc.srv.log.Error("webdriver: bidi handler panic", "method", r.method, "panic", p, "stack", string(debug.Stack()))
			res, err = nil, errorf(errUnknown, "internal error: %v", p)
		}
	}()
	return h(ss, r)
}

// ---------------------------------------------------------------------------
// Commands

type bidiHandler func(ss *Session, r *bidiRequest) (any, error)

var bidiHandlers = map[string]bidiHandler{}

type bidiRequest struct {
	conn   *bidiConn
	method string
	params map[string]jsontext.Value
}

func (r *bidiRequest) has(k string) bool {
	raw, ok := r.params[k]
	return ok && string(raw) != "null"
}

// decode decodes a parameter into v; a missing one is an error if required.
func (r *bidiRequest) decode(k string, v any, required bool) error {
	raw, ok := r.params[k]
	if !ok || string(raw) == "null" {
		if required {
			return errorf(errInvalidArgument, "missing parameter %q", k)
		}
		return nil
	}
	if err := json.Unmarshal(raw, v, wire.Decode); err != nil {
		return errorf(errInvalidArgument, "parameter %q: %v", k, jsonErrText(err))
	}
	return nil
}

func (r *bidiRequest) str(k string, required bool) (string, error) {
	var s string
	err := r.decode(k, &s, required)
	return s, err
}

func jsonErrText(err error) string {
	var se *json.SemanticError
	if errors.As(err, &se) && se.GoType != nil && se.JSONKind != 0 {
		got := map[jsontext.Kind]string{'n': "null", 't': "bool", 'f': "bool", '"': "string", '0': "number", '{': "object", '[': "array"}[se.JSONKind]
		return fmt.Sprintf("expected %s, got %s", se.GoType, got)
	}
	return err.Error()
}

// ---------------------------------------------------------------------------
// Events and subscriptions

type subscription struct {
	id       string
	events   map[string]bool // event names ("module.event")
	contexts map[string]bool // top-level browsing contexts; nil: all
	users    map[string]bool // user contexts; nil: all
}

// eventNames lists the events a subscription may name, by module.
var eventNames = map[string][]string{
	"browsingContext": {"contextCreated", "contextDestroyed", "domContentLoaded", "downloadEnd", "downloadWillBegin",
		"fragmentNavigated", "historyUpdated", "load", "navigationAborted", "navigationCommitted", "navigationFailed",
		"navigationStarted", "userPromptClosed", "userPromptOpened"},
	"script":  {"message", "realmCreated", "realmDestroyed"},
	"log":     {"entryAdded"},
	"network": {"authRequired", "beforeRequestSent", "fetchError", "responseCompleted", "responseStarted"},
	"input":   {"fileDialogOpened"},
}

// expandEvents resolves module names to their events.
func expandEvents(names []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, n := range names {
		if evs, ok := eventNames[n]; ok {
			for _, e := range evs {
				out[n+"."+e] = true
			}
			continue
		}
		mod, ev, ok := strings.Cut(n, ".")
		known := false
		for _, e := range eventNames[mod] {
			known = known || e == ev
		}
		if !ok || !known {
			if strings.Contains(mod, ":") {
				continue // extension events (goog:cdp...) are never emitted
			}
			return nil, errorf(errInvalidArgument, "unknown event %q", n)
		}
		out[n] = true
	}
	return out, nil
}

// emit sends an event to the session's connections if a subscription
// covers it. ctx is the browsing context it concerns ("" for none).
func (ss *Session) emit(method, ctx string, params map[string]any) {
	b := ss.bidi
	if b == nil {
		return
	}
	top, user := "", ""
	if ctx != "" {
		top, user = ss.topAndUser(ctx)
	}
	b.mu.Lock()
	match := false
	for _, s := range b.subs {
		if !s.events[method] {
			continue
		}
		if s.contexts != nil && (top == "" || !s.contexts[top]) {
			continue
		}
		if s.users != nil && (user == "" || !s.users[user]) {
			continue
		}
		match = true
		break
	}
	var conns []*bidiConn
	if match {
		for c := range b.conns {
			conns = append(conns, c)
		}
	}
	b.mu.Unlock()
	if !match {
		return
	}
	msg := map[string]any{"type": "event", "method": method, "params": params}
	for _, c := range conns {
		c.send(msg)
	}
}

// subscribed reports whether any subscription wants method (cheap check
// before building an expensive event).
func (ss *Session) subscribed(method string) bool {
	b := ss.bidi
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, s := range b.subs {
		if s.events[method] {
			return true
		}
	}
	return false
}

func init() {
	bidiHandlers["session.subscribe"] = func(ss *Session, r *bidiRequest) (any, error) {
		var names, contexts, users []string
		if err := r.decode("events", &names, true); err != nil {
			return nil, err
		}
		if len(names) == 0 {
			return nil, errorf(errInvalidArgument, "events must not be empty")
		}
		if err := r.decode("contexts", &contexts, false); err != nil {
			return nil, err
		}
		if err := r.decode("userContexts", &users, false); err != nil {
			return nil, err
		}
		if r.has("contexts") && r.has("userContexts") {
			return nil, errorf(errInvalidArgument, "contexts and userContexts are exclusive")
		}
		events, err := expandEvents(names)
		if err != nil {
			return nil, err
		}
		sub := &subscription{id: newID(), events: events}
		if r.has("contexts") {
			if len(contexts) == 0 {
				return nil, errorf(errInvalidArgument, "contexts must not be empty")
			}
			sub.contexts = map[string]bool{}
			for _, c := range contexts {
				if ss.contextByID(c) == nil {
					return nil, errorf(errNoSuchFrame, "no such frame: %s", c)
				}
				top, _ := ss.topAndUser(c)
				sub.contexts[top] = true
			}
		}
		if r.has("userContexts") {
			if len(users) == 0 {
				return nil, errorf(errInvalidArgument, "userContexts must not be empty")
			}
			sub.users = map[string]bool{}
			for _, u := range users {
				if ss.userContext(u) == nil {
					return nil, errorf(errNoSuchUserContext, "no such user context: %s", u)
				}
				sub.users[u] = true
			}
		}
		ss.bidi.mu.Lock()
		ss.bidi.subs = append(ss.bidi.subs, sub)
		ss.bidi.mu.Unlock()
		return map[string]any{"subscription": sub.id}, nil
	}
	bidiHandlers["session.unsubscribe"] = func(ss *Session, r *bidiRequest) (any, error) {
		b := ss.bidi
		if r.has("subscriptions") {
			var ids []string
			if err := r.decode("subscriptions", &ids, true); err != nil {
				return nil, err
			}
			b.mu.Lock()
			defer b.mu.Unlock()
			drop := map[string]bool{}
			for _, id := range ids {
				found := false
				for _, s := range b.subs {
					found = found || s.id == id
				}
				if !found {
					return nil, errorf(errInvalidArgument, "no such subscription: %s", id)
				}
				drop[id] = true
			}
			keep := b.subs[:0:0]
			for _, s := range b.subs {
				if !drop[s.id] {
					keep = append(keep, s)
				}
			}
			b.subs = keep
			return nil, nil
		}
		// by event names (deprecated form): remove the events from global
		// subscriptions
		var names []string
		if err := r.decode("events", &names, true); err != nil {
			return nil, err
		}
		events, err := expandEvents(names)
		if err != nil {
			return nil, err
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		for e := range events {
			found := false
			for _, s := range b.subs {
				found = found || (s.contexts == nil && s.events[e])
			}
			if !found {
				return nil, errorf(errInvalidArgument, "not subscribed to %s", e)
			}
		}
		var keep []*subscription
		for _, s := range b.subs {
			if s.contexts == nil {
				for e := range events {
					delete(s.events, e)
				}
				if len(s.events) == 0 {
					continue
				}
			}
			keep = append(keep, s)
		}
		b.subs = keep
		return nil, nil
	}
}

func timestamp() int64 { return time.Now().UnixMilli() }
