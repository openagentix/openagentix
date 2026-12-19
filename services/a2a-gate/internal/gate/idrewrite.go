package gate

// The answer of a message method carries the runtime's conversation id; the client must see the enciphered one (conversation.go).
// The two ids have the same length, so the change is made in place as the body passes: no body is held, no length changes, and
// a stream keeps its timing. The scan looks for a member named contextId (or context_id, any case) whose value is a canonical UUID
// and enciphers that value. A value that is not a UUID is left as it is. A name inside a string value is escaped in JSON
// (\"contextId\"), so text an agent writes cannot look like a member.

import (
	"bytes"
	"crypto/cipher"
	"io"
	"sync"
)

const (
	scanNo = iota
	scanIncomplete
	scanMatch
	maxPad = 8 // white space allowed before and after the colon
)

func lower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 32
	}
	return c
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

// scanAt looks at b[i], which is a double quote, for `"contextId" : "<uuid>"`. It returns the start of the value when it matches,
// and scanIncomplete when b ends before the answer is known.
func scanAt(b []byte, i int) (valStart, status int) {
	p := i + 1
	lit := func(s string) int {
		for k := 0; k < len(s); k++ {
			if p >= len(b) {
				return scanIncomplete
			}
			if lower(b[p]) != s[k] {
				return scanNo
			}
			p++
		}
		return scanMatch
	}
	if st := lit("context"); st != scanMatch {
		return 0, st
	}
	if p >= len(b) {
		return 0, scanIncomplete
	}
	if b[p] == '_' {
		p++
	}
	if st := lit("id"); st != scanMatch {
		return 0, st
	}
	// the closing quote of the name, a colon and the opening quote of the value, with white space before the colon and the value
	for k, step := range []byte{'"', ':', '"'} {
		if k > 0 { // white space may stand before the colon and before the value, not inside the name's quotes
			pad := 0
			for p < len(b) && isSpace(b[p]) && pad <= maxPad {
				p++
				pad++
			}
			if pad > maxPad {
				return 0, scanNo
			}
		}
		if p >= len(b) {
			return 0, scanIncomplete
		}
		if b[p] != step {
			return 0, scanNo
		}
		p++
	}
	vs := p
	for k := 0; k < 36; k++ {
		if p >= len(b) {
			return 0, scanIncomplete
		}
		c := b[p]
		if k == 8 || k == 13 || k == 18 || k == 23 {
			if c != '-' {
				return 0, scanNo
			}
		} else if hexVal(c) < 0 {
			return 0, scanNo
		}
		p++
	}
	if p >= len(b) {
		return 0, scanIncomplete
	}
	if b[p] != '"' {
		return 0, scanNo
	}
	return vs, scanMatch
}

// idMap is what a request that carries a message leaves for its answer: the cipher of the sender, and the place to write the ids
// the answer showed for the audit line.
type idMap struct {
	blk  cipher.Block
	mu   sync.Mutex
	seen bool
	// runtimeID and clientID are the first pair the answer carried.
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

// idRewriter passes a body through and enciphers each conversation id in it. It holds back only bytes that could still be the
// start of a member (at most about 70), and only until the next read.
type idRewriter struct {
	src   io.ReadCloser
	m     *idMap
	buf   [16 << 10]byte
	work  []byte
	carry []byte
	out   []byte
	err   error
}

func newIDRewriter(src io.ReadCloser, m *idMap) *idRewriter { return &idRewriter{src: src, m: m} }

func (r *idRewriter) Close() error { return r.src.Close() }

func (r *idRewriter) Read(p []byte) (int, error) {
	for len(r.out) == 0 {
		if r.err != nil {
			return 0, r.err
		}
		n, err := r.src.Read(r.buf[:])
		r.work = append(append(r.work[:0], r.carry...), r.buf[:n]...)
		r.carry = r.carry[:0]
		hold := len(r.work)
		for i := 0; i < len(r.work); {
			j := bytes.IndexByte(r.work[i:], '"')
			if j < 0 {
				break
			}
			i += j
			vs, st := scanAt(r.work, i)
			switch st {
			case scanMatch:
				val := r.work[vs : vs+36]
				old := string(val)
				if toClient(r.m.blk, val) {
					r.m.note(old, string(val))
				}
				i = vs + 36
				continue
			case scanIncomplete:
				if err == nil {
					hold = i
				}
			}
			if st == scanIncomplete {
				break
			}
			i++
		}
		if hold < len(r.work) {
			r.carry = append(r.carry, r.work[hold:]...)
			r.work = r.work[:hold]
		}
		r.out = r.work
		if err != nil {
			r.err = err
			r.out = append(r.out, r.carry...)
			r.carry = r.carry[:0]
		}
	}
	n := copy(p, r.out)
	r.out = r.out[n:]
	return n, nil
}
