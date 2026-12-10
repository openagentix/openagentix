package gate

// Conversation and task ids belong to one caller and one user (ADR 0006, Amendment 3).
//
// The runtime keeps a conversation under the id in the message. The gate never passes the id a client sends as it is: it sends
// "<client id>.<tag>", where the tag is 24 hex digits of HMAC-SHA-256 over the caller, the user and the client's id, under a
// key derived from the key file the replicas share. The same caller and user get the same id on every replica, so a
// conversation continues anywhere, and another caller or user who sends the same string gets another conversation. The gate
// keeps no state: it takes the tag off again in the answer (and in every streamed event), so the client keeps seeing its own id.
//
// Task ids are bound the other way round. The runtime makes them, so the gate puts the tag on in the answer and checks and
// takes it off in a request. A task id that carries no tag, or the tag of another caller or user, is refused.
//
// A message without a conversation id gets a random one from the gate, so the first answer already holds an id the client can
// continue with. Only the message methods and the task methods that take an id are understood; a body that does not have
// the expected shape is refused, never forwarded.

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
)

const (
	tagHex          = 24
	kindContext     = "context"
	kindTask        = "task"
	maxRewriteBody  = 16 << 20 // largest answer the gate reads whole to rewrite it
	maxEventLine    = 4 << 20  // longest line of a stream the gate rewrites
	reasonContext   = "context"
	reasonTask      = "task"
	generatedIDHex  = 32
	maxBoundIDBytes = 128
)

// keyBind is the request-scoped *binder of a request whose ids the gate bound.
const keyBind ctxKey = 4

// bindError is a refusal with the audit reason.
type bindError struct{ reason string }

func (e bindError) Error() string { return "refused: " + e.reason }

type binder struct {
	key          *UserKey
	caller, user string
}

func lenPrefixed(parts ...string) []byte {
	var b bytes.Buffer
	for _, p := range parts {
		var n [4]byte
		binary.BigEndian.PutUint32(n[:], uint32(len(p)))
		b.Write(n[:])
		b.WriteString(p)
	}
	return b.Bytes()
}

func (b *binder) tag(kind, id string) string {
	m := hmac.New(sha256.New, b.key.conv)
	m.Write(lenPrefixed(kind, b.caller, b.user, id))
	return hex.EncodeToString(m.Sum(nil))[:tagHex]
}

func (b *binder) bind(kind, id string) string { return id + "." + b.tag(kind, id) }

// unbind returns the id without its tag, and whether the tag is the one for this caller and user.
func (b *binder) unbind(kind, s string) (string, bool) {
	i := len(s) - tagHex - 1
	if i < 1 || s[i] != '.' {
		return "", false
	}
	id := s[:i]
	if !hmac.Equal([]byte(s[i+1:]), []byte(b.tag(kind, id))) {
		return "", false
	}
	return id, true
}

// norm is the name of a member with case and underscores ignored: the runtime may read "context_id" and "contextId" alike.
func norm(k string) string { return strings.ToLower(strings.ReplaceAll(k, "_", "")) }

// member finds the one member whose name is name (ignoring case and underscores). Two spellings in one object are an error: the
// runtime could read the one the gate did not.
func member(m map[string]any, name string) (key string, val any, found bool, err error) {
	for k, v := range m {
		if norm(k) != name {
			continue
		}
		if found {
			return "", nil, false, bindError{reasonContext}
		}
		key, val, found = k, v, true
	}
	return
}

func (b *binder) newID() (string, error) {
	var r [generatedIDHex / 2]byte
	if _, err := rand.Read(r[:]); err != nil {
		return "", errors.New("no random source")
	}
	return hex.EncodeToString(r[:]), nil
}

func decodeObject(body []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var top map[string]any
	if err := dec.Decode(&top); err != nil || top == nil {
		return nil, bindError{reasonContext}
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, bindError{reasonContext}
	}
	return top, nil
}

func encode(v any) ([]byte, error) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(out.Bytes(), "\n"), nil
}

func object(v any, found bool) (map[string]any, error) {
	m, ok := v.(map[string]any)
	if !found || !ok {
		return nil, bindError{reasonContext}
	}
	return m, nil
}

// rewriteRequest binds the ids in a request body. route is routeRPC for the JSON-RPC route, else the method of the REST
// path; method is the JSON-RPC method (the same as route for the REST routes). It returns the new body and the id the client
// will see for the conversation ("" for a task method).
func (b *binder) rewriteRequest(body []byte, route, method string) (out []byte, clientCtx string, err error) {
	top, err := decodeObject(body)
	if err != nil {
		return nil, "", err
	}
	var holder map[string]any = top
	if route == routeRPC {
		_, pv, found, err := member(top, "params")
		if err != nil {
			return nil, "", err
		}
		if holder, err = object(pv, found); err != nil {
			return nil, "", err
		}
	}
	if method == "SendMessage" || method == "SendStreamingMessage" {
		_, mv, found, err := member(holder, "message")
		if err != nil {
			return nil, "", err
		}
		msg, err := object(mv, found)
		if err != nil {
			return nil, "", err
		}
		if clientCtx, err = b.bindMessage(msg); err != nil {
			return nil, "", err
		}
	} else if err := b.bindTaskParams(holder); err != nil {
		return nil, "", err
	}
	out, err = encode(top)
	return out, clientCtx, err
}

func (b *binder) bindMessage(msg map[string]any) (string, error) {
	tk, tv, hasTask, err := member(msg, "taskid")
	if err != nil {
		return "", err
	}
	if hasTask {
		s, ok := tv.(string)
		if !ok {
			return "", bindError{reasonTask}
		}
		id, ok := b.unbind(kindTask, s)
		if !ok {
			return "", bindError{reasonTask}
		}
		msg[tk] = id
	}
	rk, rv, hasRef, err := member(msg, "referencetaskids")
	if err != nil {
		return "", err
	}
	if hasRef {
		list, ok := rv.([]any)
		if !ok {
			return "", bindError{reasonTask}
		}
		for i, e := range list {
			s, ok := e.(string)
			if !ok {
				return "", bindError{reasonTask}
			}
			id, ok := b.unbind(kindTask, s)
			if !ok {
				return "", bindError{reasonTask}
			}
			list[i] = id
		}
		msg[rk] = list
	}
	ck, cv, hasCtx, err := member(msg, "contextid")
	if err != nil {
		return "", err
	}
	if !hasCtx {
		if hasTask {
			return "", nil // the runtime takes the conversation from the task, which belongs to this caller and user
		}
		id, err := b.newID()
		if err != nil {
			return "", err
		}
		msg["contextId"] = b.bind(kindContext, id)
		return id, nil
	}
	s, ok := cv.(string)
	if !ok || !contextIDOK.MatchString(s) {
		return "", bindError{reasonContext}
	}
	msg[ck] = b.bind(kindContext, s)
	return s, nil
}

// taskParamKeys are the members a task method may carry besides the task id; any other member could name a task in a
// way the gate does not read.
var taskParamKeys = map[string]bool{"id": true, "historylength": true, "metadata": true, "tenant": true}

func (b *binder) bindTaskParams(params map[string]any) error {
	for k := range params {
		if !taskParamKeys[norm(k)] {
			return bindError{reasonTask}
		}
	}
	k, v, found, err := member(params, "id")
	if err != nil {
		return bindError{reasonTask}
	}
	s, ok := v.(string)
	if !found || !ok {
		return bindError{reasonTask}
	}
	id, ok := b.unbind(kindTask, s)
	if !ok {
		return bindError{reasonTask}
	}
	params[k] = id
	return nil
}

// walk maps the ids of an answer back for the client. Message parts and metadata are the agent's content and are not read.
func (b *binder) walk(v any) {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			b.walk(e)
		}
	case map[string]any:
		hasCtx := false
		for k := range x {
			if norm(k) == "contextid" {
				hasCtx = true
			}
		}
		for k, val := range x {
			switch norm(k) {
			case "contextid":
				if s, ok := val.(string); ok {
					if id, ok := b.unbind(kindContext, s); ok {
						x[k] = id
					}
				}
			case "taskid":
				if s, ok := val.(string); ok && s != "" && len(s) <= maxBoundIDBytes {
					x[k] = b.bind(kindTask, s)
				}
			case "referencetaskids":
				if l, ok := val.([]any); ok {
					for i, e := range l {
						if s, ok := e.(string); ok && s != "" && len(s) <= maxBoundIDBytes {
							l[i] = b.bind(kindTask, s)
						}
					}
				}
			case "id":
				// a task has an id and a contextId; a message has messageId instead
				if s, ok := val.(string); ok && hasCtx && s != "" && len(s) <= maxBoundIDBytes {
					x[k] = b.bind(kindTask, s)
				}
			case "parts", "metadata":
			default:
				b.walk(val)
			}
		}
	}
}

// mapJSON rewrites one JSON value; text that is not a JSON object or array is returned as it is.
func (b *binder) mapJSON(in []byte) []byte {
	t := bytes.TrimSpace(in)
	if len(t) == 0 || (t[0] != '{' && t[0] != '[') {
		return in
	}
	dec := json.NewDecoder(bytes.NewReader(t))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return in
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return in
	}
	b.walk(v)
	out, err := encode(v)
	if err != nil {
		return in
	}
	return out
}

// rewriteResponse maps the ids in the answer of the runtime back. JSON is read whole (up to maxRewriteBody); an event
// stream is read line by line, so a streamed event is delivered as soon as it arrives.
func (b *binder) rewriteResponse(resp *http.Response) error {
	if resp.Body == nil || resp.Body == http.NoBody {
		return nil
	}
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	sse := mt == "text/event-stream"
	if !sse && mt != "application/json" && !strings.HasSuffix(mt, "+json") {
		return nil
	}
	if resp.Header.Get("Content-Encoding") != "" {
		return errors.New("the answer is encoded and cannot be rewritten")
	}
	if sse {
		resp.Body = &eventRewriter{src: resp.Body, br: bufio.NewReaderSize(resp.Body, 64<<10), b: b}
		resp.ContentLength = -1
		resp.Header.Del("Content-Length")
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxRewriteBody+1))
	_ = resp.Body.Close()
	if err != nil || len(raw) > maxRewriteBody {
		return errors.New("the answer could not be read whole")
	}
	out := b.mapJSON(raw)
	resp.Body = io.NopCloser(bytes.NewReader(out))
	resp.ContentLength = int64(len(out))
	resp.Header.Set("Content-Length", strconv.Itoa(len(out)))
	return nil
}

// eventRewriter reads a stream line by line and maps the ids in each "data:" line.
type eventRewriter struct {
	src     io.ReadCloser
	br      *bufio.Reader
	b       *binder
	pending []byte
	err     error
}

func (e *eventRewriter) Close() error { return e.src.Close() }

func (e *eventRewriter) Read(p []byte) (int, error) {
	for len(e.pending) == 0 {
		if e.err != nil {
			return 0, e.err
		}
		line, err := e.readLine()
		e.err = err
		e.pending = e.transform(line)
	}
	n := copy(p, e.pending)
	e.pending = e.pending[n:]
	return n, nil
}

func (e *eventRewriter) readLine() ([]byte, error) {
	var line []byte
	for {
		chunk, err := e.br.ReadSlice('\n')
		line = append(line, chunk...)
		if len(line) > maxEventLine {
			return nil, errors.New("a streamed line is longer than the gate rewrites")
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return line, err
	}
}

func (e *eventRewriter) transform(line []byte) []byte {
	rest, ok := bytes.CutPrefix(line, []byte("data:"))
	if !ok {
		return line
	}
	body := bytes.TrimRight(rest, "\r\n")
	end := rest[len(body):]
	lead := body[:len(body)-len(bytes.TrimLeft(body, " "))]
	out := e.b.mapJSON(bytes.TrimLeft(body, " "))
	res := make([]byte, 0, len("data:")+len(lead)+len(out)+len(end))
	res = append(res, "data:"...)
	res = append(res, lead...)
	res = append(res, out...)
	return append(res, end...)
}
