package gate

// The answer to a message carries the runtime's conversation id; the client must see the enciphered one (conversation.go). The two
// ids have the same length, so the change is made in place as the body passes: no body is held, no length changes, and a stream
// keeps its timing.
//
// Only one id is changed: the id this turn is bound to. For a message that continues a conversation it is the id the gate just
// sent to the runtime. For a message that starts one it is the first id at an envelope position of the answer. And only at
// envelope positions: a member named contextId (or context_id) whose value is a canonical UUID, in an object that is reached from
// the top only through the members result, task, message, status, statusUpdate, artifactUpdate and history (arrays only under
// history). Anything else is left as it came: another id at an envelope position, and every contextId inside parts, data,
// metadata, artifacts or extensions. So text and data that a sender or an agent puts in an answer cannot make the gate encipher a
// value of their choice. A value that is left as it came is not usable by any caller, because every id in a request is deciphered
// with the key of the sender first.
//
// The body is read with a small state machine that knows strings, escapes and nesting, so a name that merely ends in an escaped
// quote is not a member.

import (
	"crypto/cipher"
	"io"
	"sync"
)

const (
	maxDepth = 12 // frames tracked; deeper levels are counted and are never envelope positions
	maxKey   = 16 // longest member name kept for comparison
)

type keyClass uint8

const (
	keyOther keyClass = iota
	keyContext
	keyEnv // status: an envelope member that is never the place of an id of a new conversation
	keyHistory
	keyResult // result
	keyHolder // task, message, statusUpdate, artifactUpdate: the objects that carry the id of the turn
)

// holderKeys are the members that carry the id of the turn directly. Others (parts, data, metadata, artifacts, artifact, extensions) never are
// on an envelope path.
var holderKeys = map[string]bool{
	"task": true, "message": true, "statusUpdate": true, "artifactUpdate": true, "status_update": true, "artifact_update": true,
}

func lower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 32
	}
	return c
}

func classify(k []byte) keyClass {
	switch {
	case holderKeys[string(k)]:
		return keyHolder
	case string(k) == "result":
		return keyResult
	case string(k) == "status":
		return keyEnv
	}
	if string(k) == "history" {
		return keyHistory
	}
	s := make([]byte, len(k))
	for i, c := range k {
		s[i] = lower(c)
	}
	if str := string(s); str == "contextid" || str == "context_id" {
		return keyContext
	}
	return keyOther
}

type jframe struct {
	arr       bool
	env       bool // on an envelope path: every member name above it is an envelope name
	pin       bool // the id of a new conversation may be taken from here: the top, result, and the objects task, message, statusUpdate and artifactUpdate directly under them
	leaf      bool // one of those objects: nothing below it may pin
	expectKey bool // object: the next string is a member name
}

// scanState is the state of the reader of the body. It holds only values, so a copy is a snapshot.
type scanState struct {
	stack    [maxDepth]jframe
	depth    int // frames in use
	over     int // levels beyond maxDepth
	inStr    bool
	esc      bool
	isKey    bool
	isCand   bool // the string is the value of an envelope contextId
	strLen   int  // bytes of the string so far
	keyBuf   [maxKey]byte
	keyLen   int // bytes kept; keyLong when the name did not fit or had an escape
	keyLong  bool
	cur      keyClass // class of the name before the value being read
	candFrom int      // index in the work buffer of the opening quote of a candidate
}

// frameEnv says whether a container opened under a member of class cur, inside the frame f, is on an envelope path.
func frameEnv(f jframe, cur keyClass, arr bool) bool {
	switch {
	case f.arr:
		return f.env && !arr // an object in the history array
	case arr:
		return f.env && cur == keyHistory
	}
	return f.env && (cur == keyEnv || cur == keyHolder || cur == keyResult)
}

// idMap is what a request that carries a message leaves for its answer: the cipher of the sender, the id the turn is bound to,
// and the first pair of ids that the answer showed, for the audit line.
type idMap struct {
	blk    cipher.Block
	pin    [16]byte // the id the turn is bound to, as the runtime holds it
	pinned bool
	mu     sync.Mutex
	seen   bool
	// runtimeID and clientID are the pair the answer carried.
	runtimeID, clientID string
}

func (m *idMap) note(runtimeID, clientID string) {
	m.mu.Lock()
	if !m.seen {
		m.seen, m.runtimeID, m.clientID = true, runtimeID, clientID
	}
	m.mu.Unlock()
}

func (m *idMap) first() (runtimeID, clientID string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runtimeID, m.clientID, m.seen
}

// idRewriter passes a body through and enciphers the id of the turn at envelope positions. It holds back only an unfinished string
// that could be such an id (at most 38 bytes), and only until the next read.
type idRewriter struct {
	src   io.ReadCloser
	m     *idMap
	st    scanState
	snap  scanState
	buf   [16 << 10]byte
	work  []byte
	carry []byte
	out   []byte
	err   error
}

func newIDRewriter(src io.ReadCloser, m *idMap) *idRewriter { return &idRewriter{src: src, m: m} }

func (r *idRewriter) Close() error { return r.src.Close() }

// scan reads work[from:] and enciphers in place. It returns the index from which bytes must be held back (len(work) when none).
func (r *idRewriter) scan(final bool) int {
	st := &r.st
	w := r.work
	for i := 0; i < len(w); i++ {
		c := w[i]
		if st.inStr {
			if st.esc {
				st.esc = false
				st.strLen++
				if st.isKey {
					st.keyLong = true
				}
				st.isCand = false
				continue
			}
			switch c {
			case '\\':
				st.esc = true
				st.isCand = false
				if st.isKey {
					st.keyLong = true
				}
			case '"':
				st.inStr = false
				switch {
				case st.isKey:
					st.cur = keyOther
					if !st.keyLong {
						st.cur = classify(st.keyBuf[:st.keyLen])
					}
					st.stack[st.depth-1].expectKey = false
				case st.isCand && st.strLen == 36:
					r.rewrite(w[st.candFrom+1:st.candFrom+37], st.stack[st.depth-1].pin)
				}
				st.isKey, st.isCand = false, false
			default:
				if st.isKey {
					if st.keyLen < maxKey {
						st.keyBuf[st.keyLen] = c
						st.keyLen++
					} else {
						st.keyLong = true
					}
				}
				st.strLen++
				if st.isCand && st.strLen > 36 {
					st.isCand = false
				}
			}
			continue
		}
		switch c {
		case '"':
			isKey := st.depth > 0 && !st.stack[st.depth-1].arr && st.stack[st.depth-1].expectKey
			st.inStr, st.esc, st.isKey, st.strLen = true, false, isKey, 0
			st.keyLen, st.keyLong = 0, false
			st.isCand = !isKey && st.cur == keyContext && st.depth > 0 && st.over == 0 && !st.stack[st.depth-1].arr && st.stack[st.depth-1].env
			if st.isCand {
				st.candFrom = i
				r.snap = r.st // the state before the quote: a string cut by the end of the read is read again from here
				r.snap.inStr, r.snap.isKey, r.snap.isCand, r.snap.strLen = false, false, false, 0
			}
		case '{', '[':
			r.push(c == '[')
		case '}', ']':
			if st.over > 0 {
				st.over--
			} else if st.depth > 0 {
				st.depth--
			}
			st.cur = keyOther
		case ',':
			if st.depth > 0 && st.over == 0 && !st.stack[st.depth-1].arr {
				st.stack[st.depth-1].expectKey = true
			}
			st.cur = keyOther
		}
	}
	if st.inStr && st.isCand && !final {
		return st.candFrom
	}
	return len(w)
}

func (r *idRewriter) push(arr bool) {
	st := &r.st
	if st.over > 0 || st.depth == maxDepth {
		st.over++
		st.cur = keyOther
		return
	}
	env := st.depth == 0 && !arr // the top is an envelope
	if st.depth > 0 {
		env = frameEnv(st.stack[st.depth-1], st.cur, arr)
	}
	pin, leaf := st.depth == 0 && !arr, false
	if st.depth > 0 {
		par := st.stack[st.depth-1]
		pin = !arr && !par.arr && par.pin && !par.leaf && ((st.cur == keyResult && st.depth == 1) || st.cur == keyHolder)
		leaf = pin && st.cur == keyHolder
	}
	st.stack[st.depth] = jframe{arr: arr, env: env, pin: pin, leaf: leaf, expectKey: !arr}
	st.depth++
	st.cur = keyOther
}

// rewrite enciphers the id in val when it is the id of the turn. A turn that starts a conversation takes its id only where canPin says
// so, and never from deeper objects, so an agent that echoes the sender's message cannot make the sender's value the id of the turn.
func (r *idRewriter) rewrite(val []byte, canPin bool) {
	u, ok := parseUUID(val)
	if !ok {
		return
	}
	if !r.m.pinned {
		if !canPin {
			return
		}
		r.m.pin, r.m.pinned = u, true
	} else if u != r.m.pin {
		return
	}
	old := string(val)
	if toClient(r.m.blk, val) {
		r.m.note(old, string(val))
	}
}

func (r *idRewriter) Read(p []byte) (int, error) {
	for len(r.out) == 0 {
		if r.err != nil {
			return 0, r.err
		}
		n, err := r.src.Read(r.buf[:])
		r.work = append(append(r.work[:0], r.carry...), r.buf[:n]...)
		r.carry = r.carry[:0]
		hold := r.scan(err != nil)
		if hold < len(r.work) {
			// an unfinished string that could be an id: hold it, and read it again from its opening quote with the state of before
			r.st = r.snap
			r.carry = append(r.carry, r.work[hold:]...)
			r.work = r.work[:hold]
		}
		r.out = r.work
		if err != nil {
			r.err = err
		}
	}
	n := copy(p, r.out)
	r.out = r.out[n:]
	return n, nil
}
