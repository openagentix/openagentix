// Package kubetest is a small fake Kubernetes API server for tests. It speaks just enough REST: get, list (with label
// selectors and limit/continue pagination), watch (resume by resourceVersion, forced 410), create (409 when present),
// server-side apply, merge patch (also on /status), update, and delete (finalizers hold an object with deletionTimestamp).
// It records every request so a test can assert what was sent, and what was never sent.
//
// Server-side apply is modelled for the fields a client sends: the leaf paths (maps are descended, lists and scalars
// are leaves) of the last apply are remembered per object, and a later apply that no longer sends a path removes it from
// the object. It does not model several field managers, conflicts, list merge keys or defaulting.
package kubetest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Object = map[string]any

// Request is one recorded call.
type Request struct {
	Method      string
	Path        string
	Query       string
	ContentType string
	Body        []byte
}

type event struct {
	rv  int
	typ string
	obj Object
}

type Server struct {
	*httptest.Server
	mu      sync.Mutex
	objs    map[string]Object // "plural/ns/name"
	events  map[string][]event
	rv      int
	log     []Request
	gone    map[string]string
	owned   map[string]map[string]bool // "plural/ns/name" -> leaf paths of the last server-side apply
	kick    map[string]chan struct{}   // "plural/ns" -> closed to end the open watches of the collection
	schemas map[string]Object          // plural -> status schema (StatusSchema)
	// Intercept, when set, may answer a request itself (return handled=true) before the fake does. It runs without the lock.
	Intercept func(r Request) (code int, body any, handled bool)
}

func New() *Server {
	s := &Server{objs: map[string]Object{}, events: map[string][]event{}, gone: map[string]string{}, owned: map[string]map[string]bool{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	return s
}

func deepCopy(o Object) Object {
	b, _ := json.Marshal(o)
	var c Object
	_ = json.Unmarshal(b, &c)
	return c
}

func meta(o Object) Object {
	m, _ := o["metadata"].(Object)
	if m == nil {
		m = Object{}
		o["metadata"] = m
	}
	return m
}

// Seed stores an object as if it had been created, and emits an ADDED event.
func (s *Server) Seed(plural string, o Object) Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	o = deepCopy(o)
	m := meta(o)
	ns, _ := m["namespace"].(string)
	name, _ := m["name"].(string)
	s.stampNew(o)
	s.objs[key(plural, ns, name)] = o
	s.emit(plural, ns, "ADDED", o)
	return deepCopy(o)
}

// SeedNamespace stores a Namespace object, which is cluster scoped and answers only a GET by name (see handle). phase is "Active" or "Terminating"; a
// Terminating namespace also has a deletionTimestamp, as the API server writes it.
func (s *Server) SeedNamespace(name, phase string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := Object{"apiVersion": "v1", "kind": "Namespace", "metadata": Object{"name": name}, "status": Object{"phase": phase}}
	if phase == "Terminating" {
		meta(o)["deletionTimestamp"] = "2026-12-28T10:00:00Z"
	}
	s.stampNew(o)
	s.objs[key("namespaces", "", name)] = o
}

// DeleteNamespaceObject removes a Namespace object: a GET of it is then a 404.
func (s *Server) DeleteNamespaceObject(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objs, key("namespaces", "", name))
}

// Get returns a copy of a stored object.
func (s *Server) Get(plural, ns, name string) (Object, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.objs[key(plural, ns, name)]
	if !ok {
		return nil, false
	}
	return deepCopy(o), true
}

// List returns copies of all objects of a plural in a namespace, sorted by name.
func (s *Server) List(plural, ns string) []Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.list(plural, ns, "")
}

// Modify changes a stored object under the lock (a test playing another actor) and emits MODIFIED.
func (s *Server) Modify(plural, ns, name string, f func(Object)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.objs[key(plural, ns, name)]
	f(o)
	s.bump(o)
	s.emit(plural, ns, "MODIFIED", o)
}

// GoneNextWatch makes the next watch of a collection fail: mode "http" answers 410 Gone with the HTTP status and "event" with an ERROR event; "error"
// opens the watch and sends an ERROR event with code 500; "cut" opens the watch and ends the stream in the middle of an event.
func (s *Server) GoneNextWatch(plural, ns, mode string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gone[plural+"/"+ns] = mode
}

// DropWatches ends the open watches of a collection now, and makes the next watch of it answer like GoneNextWatch(mode): the client has to list again.
func (s *Server) DropWatches(plural, ns, mode string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := plural + "/" + ns
	s.gone[k] = mode
	if s.kick != nil && s.kick[k] != nil {
		close(s.kick[k])
		delete(s.kick, k)
	}
}

// EndWatches ends the open watches of a collection cleanly (the stream just closes, as at a server timeout). The next watch is answered as usual.
func (s *Server) EndWatches(plural, ns string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := plural + "/" + ns
	if s.kick != nil && s.kick[k] != nil {
		close(s.kick[k])
		delete(s.kick, k)
	}
}

// Requests returns a copy of the request log.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.log...)
}

// ResetRequests empties the request log, so that a test can count what one step of its own sent.
func (s *Server) ResetRequests() {
	s.mu.Lock()
	s.log = nil
	s.mu.Unlock()
}

// DryRun says whether the request asked for a dry run (dryRun=All): the API server runs authorization, admission and validation for it and stores nothing.
func (r Request) DryRun() bool {
	v, _ := url.ParseQuery(r.Query)
	return v.Get("dryRun") != ""
}

// Matching returns the logged requests of a method whose path contains sub. A dry-run request is not counted: it writes nothing (see MatchingDryRun).
func (s *Server) Matching(method, sub string) []Request { return s.matching(method, sub, false) }

// MatchingDryRun returns the logged dry-run requests of a method whose path contains sub.
func (s *Server) MatchingDryRun(method, sub string) []Request { return s.matching(method, sub, true) }

func (s *Server) matching(method, sub string, dry bool) []Request {
	var out []Request
	for _, r := range s.Requests() {
		if r.Method == method && strings.Contains(r.Path, sub) && r.DryRun() == dry {
			out = append(out, r)
		}
	}
	return out
}

// History returns, oldest first, every version of one object that an event of the server carried (added, modified, deleted). A test uses it to replay a late event.
func (s *Server) History(plural, ns, name string) []Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Object
	for _, ev := range s.events[plural+"/"+ns] {
		if meta(ev.obj)["name"] == name {
			out = append(out, deepCopy(ev.obj))
		}
	}
	return out
}

func key(plural, ns, name string) string { return plural + "/" + ns + "/" + name }

func (s *Server) bump(o Object) {
	s.rv++
	meta(o)["resourceVersion"] = strconv.Itoa(s.rv)
}

func (s *Server) stampNew(o Object) {
	m := meta(o)
	if _, ok := m["uid"]; !ok {
		m["uid"] = fmt.Sprintf("%08x-0000-4000-8000-%012x", s.rv+1, s.rv+1) // UUID-shaped, like the real API server's
	}
	if _, ok := m["creationTimestamp"]; !ok {
		m["creationTimestamp"] = time.Now().UTC().Format(time.RFC3339)
	}
	if _, ok := m["generation"]; !ok {
		m["generation"] = float64(1)
	}
	s.bump(o)
}

func (s *Server) emit(plural, ns, typ string, o Object) {
	rv, _ := strconv.Atoi(meta(o)["resourceVersion"].(string))
	k := plural + "/" + ns
	s.events[k] = append(s.events[k], event{rv: rv, typ: typ, obj: deepCopy(o)})
}

func (s *Server) list(plural, ns, selector string) []Object {
	var out []Object
	prefix := plural + "/" + ns + "/"
	for k, o := range s.objs {
		if strings.HasPrefix(k, prefix) && matches(o, selector) {
			out = append(out, deepCopy(o))
		}
	}
	sort.Slice(out, func(i, j int) bool { return meta(out[i])["name"].(string) < meta(out[j])["name"].(string) })
	return out
}

func matches(o Object, selector string) bool {
	if selector == "" {
		return true
	}
	labels, _ := meta(o)["labels"].(Object)
	for _, part := range strings.Split(selector, ",") {
		k, v, eq := strings.Cut(part, "=")
		if !eq { // "key" alone selects every object that has the label
			if _, ok := labels[k]; !ok {
				return false
			}
			continue
		}
		if labels[k] != v {
			return false
		}
	}
	return true
}

// parse reads /api/v1/namespaces/<ns>/<plural>[/<name>[/<sub>]] and /apis/<g>/<v>/namespaces/<ns>/<plural>[...].
func parse(path string) (ns, plural, name, sub string, ok bool) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	i := -1
	for j, p := range parts {
		if p == "namespaces" {
			i = j
			break
		}
	}
	if i < 0 || len(parts) < i+3 {
		return
	}
	ns, plural = parts[i+1], parts[i+2]
	if len(parts) > i+3 {
		name = parts[i+3]
	}
	if len(parts) > i+4 {
		sub = parts[i+4]
	}
	return ns, plural, name, sub, true
}

func status(w http.ResponseWriter, code int, reason string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(Object{"kind": "Status", "apiVersion": "v1", "status": "Failure", "code": code, "reason": reason, "message": "fake message that a client must not copy"})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func merge(dst, patch Object) {
	for k, v := range patch {
		if v == nil {
			delete(dst, k)
			continue
		}
		pm, pok := v.(map[string]any)
		dm, dok := dst[k].(map[string]any)
		if pok && dok {
			merge(dm, pm)
			continue
		}
		dst[k] = v
	}
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	req := Request{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, ContentType: r.Header.Get("Content-Type"), Body: body}
	s.mu.Lock()
	s.log = append(s.log, req)
	s.mu.Unlock()
	if s.Intercept != nil {
		if code, b, ok := s.Intercept(req); ok {
			writeJSON(w, code, b)
			return
		}
	}
	// a cluster-scoped GET of one Namespace by name, and nothing else of that path (a list or a watch of namespaces is a 404)
	if parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/"); r.Method == http.MethodGet && len(parts) == 4 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "namespaces" && r.URL.Query().Get("watch") == "" {
		if o, ok := s.Get("namespaces", "", parts[3]); ok {
			writeJSON(w, 200, o)
			return
		}
		status(w, 404, "NotFound")
		return
	}
	ns, plural, name, sub, ok := parse(r.URL.Path)
	if !ok {
		status(w, 404, "NotFound")
		return
	}
	q := r.URL.Query()
	switch {
	case r.Method == http.MethodGet && name == "" && q.Get("watch") == "true":
		s.watch(w, r, plural, ns, q.Get("resourceVersion"), q.Get("labelSelector"))
	case r.Method == http.MethodGet && name == "":
		s.mu.Lock()
		items := s.list(plural, ns, q.Get("labelSelector"))
		if fs := q.Get("fieldSelector"); fs != "" {
			want, ok := strings.CutPrefix(fs, "metadata.name=")
			if !ok {
				s.mu.Unlock()
				status(w, 400, "BadRequest")
				return
			}
			kept := items[:0]
			for _, o := range items {
				if meta(o)["name"] == want {
					kept = append(kept, o)
				}
			}
			items = kept
		}
		rv := strconv.Itoa(s.rv)
		s.mu.Unlock()
		md := Object{"resourceVersion": rv}
		if lim, _ := strconv.Atoi(q.Get("limit")); lim > 0 {
			start, _ := strconv.Atoi(q.Get("continue"))
			if start > len(items) {
				start = len(items)
			}
			end := start + lim
			if end < len(items) {
				md["continue"] = strconv.Itoa(end)
			} else {
				end = len(items)
			}
			items = items[start:end]
		}
		writeJSON(w, 200, Object{"kind": "List", "metadata": md, "items": items})
	case r.Method == http.MethodGet:
		o, ok := s.Get(plural, ns, name)
		if !ok {
			status(w, 404, "NotFound")
			return
		}
		writeJSON(w, 200, o)
	case r.Method == http.MethodPost && name == "":
		s.create(w, plural, ns, body)
	case r.Method == http.MethodPatch && req.DryRun():
		s.dryPatch(w, plural, ns, name, req.ContentType, body)
	case r.Method == http.MethodPatch:
		s.patch(w, plural, ns, name, sub, req.ContentType, body)
	case r.Method == http.MethodPut:
		s.update(w, plural, ns, name, body)
	case r.Method == http.MethodDelete:
		s.delete(w, plural, ns, name, body)
	default:
		status(w, 405, "MethodNotAllowed")
	}
}

func (s *Server) create(w http.ResponseWriter, plural, ns string, body []byte) {
	var o Object
	if json.Unmarshal(body, &o) != nil {
		status(w, 400, "BadRequest")
		return
	}
	name, _ := meta(o)["name"].(string)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.objs[key(plural, ns, name)]; ok {
		status(w, 409, "AlreadyExists")
		return
	}
	meta(o)["namespace"] = ns
	s.stampNew(o)
	s.objs[key(plural, ns, name)] = o
	s.emit(plural, ns, "ADDED", o)
	writeJSON(w, 201, deepCopy(o))
}

// dryPatch answers a dry-run apply or merge patch as the real one would (201 for an object that does not exist yet, 200 for one that does, with the merged
// object) and keeps nothing: no object, no event, no resourceVersion, no uid.
func (s *Server) dryPatch(w http.ResponseWriter, plural, ns, name, ct string, body []byte) {
	var p Object
	if json.Unmarshal(body, &p) != nil {
		status(w, 400, "BadRequest")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, exists := s.objs[key(plural, ns, name)]
	switch {
	case !exists && strings.HasPrefix(ct, "application/apply-patch"):
		meta(p)["namespace"] = ns
		writeJSON(w, 201, p)
	case !exists:
		status(w, 404, "NotFound")
	default:
		next := deepCopy(cur)
		merge(next, p)
		writeJSON(w, 200, next)
	}
}

func (s *Server) patch(w http.ResponseWriter, plural, ns, name, sub, ct string, body []byte) {
	var p Object
	if json.Unmarshal(body, &p) != nil {
		status(w, 400, "BadRequest")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(plural, ns, name)
	cur, exists := s.objs[k]
	apply := strings.HasPrefix(ct, "application/apply-patch")
	switch {
	case !exists && apply:
		meta(p)["namespace"] = ns
		sent := leafPaths(p) // what the applier sent, before the server adds its own fields
		s.stampNew(p)
		s.objs[k] = p
		s.owned[k] = sent
		s.emit(plural, ns, "ADDED", p)
		writeJSON(w, 201, deepCopy(p))
		return
	case !exists:
		status(w, 404, "NotFound")
		return
	case !apply && !strings.HasPrefix(ct, "application/merge-patch+json"):
		status(w, 415, "UnsupportedMediaType")
		return
	}
	before, _ := json.Marshal(cur["spec"])
	if sub == "status" {
		if sc := s.schemas[plural]; sc != nil {
			next := deepCopy(cur)
			merge(next, Object{"status": p["status"]})
			var errs []string
			checkSchema(sc, next["status"], "status", &errs)
			if len(errs) > 0 {
				invalid(w, errs)
				return
			}
		}
		merge(cur, Object{"status": p["status"]})
	} else {
		if apply {
			s.removeUnsent(k, cur, p)
		}
		merge(cur, p)
		if after, _ := json.Marshal(cur["spec"]); string(before) != string(after) {
			m := meta(cur)
			g, _ := m["generation"].(float64)
			m["generation"] = g + 1
		}
	}
	s.bump(cur)
	s.emit(plural, ns, "MODIFIED", cur)
	writeJSON(w, 200, deepCopy(cur))
}

// leafPaths lists the paths of the leaves of o: maps are descended, everything else (lists included) is a leaf.
func leafPaths(o Object) map[string]bool {
	out := map[string]bool{}
	var walk func(prefix string, m map[string]any)
	walk = func(prefix string, m map[string]any) {
		for k, v := range m {
			if sub, ok := v.(map[string]any); ok && len(sub) > 0 {
				walk(prefix+k+"\x00", sub)
				continue
			}
			out[prefix+k] = true
		}
	}
	walk("", o)
	return out
}

// removeUnsent deletes from cur the leaves the previous apply owned and this apply (p) no longer sends, then records p's
// leaves as the owned set. A leaf another writer changed is still removed: one field manager is modelled.
func (s *Server) removeUnsent(k string, cur, p Object) {
	now := leafPaths(p)
	for path := range s.owned[k] {
		if now[path] {
			continue
		}
		parts := strings.Split(path, "\x00")
		m := cur
		for _, part := range parts[:len(parts)-1] {
			next, ok := m[part].(map[string]any)
			if !ok {
				m = nil
				break
			}
			m = next
		}
		if m != nil {
			delete(m, parts[len(parts)-1])
		}
	}
	s.owned[k] = now
}

func (s *Server) update(w http.ResponseWriter, plural, ns, name string, body []byte) {
	var o Object
	if json.Unmarshal(body, &o) != nil {
		status(w, 400, "BadRequest")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(plural, ns, name)
	cur, ok := s.objs[k]
	if !ok {
		status(w, 404, "NotFound")
		return
	}
	if rv, _ := meta(o)["resourceVersion"].(string); rv != "" && rv != meta(cur)["resourceVersion"] {
		status(w, 409, "Conflict")
		return
	}
	// metadata other than finalizers, labels and annotations is kept; status is kept (it has its own subresource)
	keep := deepCopy(cur)
	o["status"] = keep["status"]
	for _, f := range []string{"uid", "creationTimestamp", "generation", "deletionTimestamp"} {
		if v, ok := meta(keep)[f]; ok {
			meta(o)[f] = v
		} else {
			delete(meta(o), f)
		}
	}
	s.bump(o)
	if _, deleting := meta(o)["deletionTimestamp"]; deleting {
		if fin, _ := meta(o)["finalizers"].([]any); len(fin) == 0 {
			delete(s.objs, k)
			s.emit(plural, ns, "DELETED", o)
			writeJSON(w, 200, deepCopy(o))
			return
		}
	}
	s.objs[k] = o
	s.emit(plural, ns, "MODIFIED", o)
	writeJSON(w, 200, deepCopy(o))
}

func (s *Server) delete(w http.ResponseWriter, plural, ns, name string, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(plural, ns, name)
	o, ok := s.objs[k]
	if !ok {
		status(w, 404, "NotFound")
		return
	}
	var opts struct {
		Preconditions struct {
			UID string `json:"uid"`
		} `json:"preconditions"`
	}
	if len(body) > 0 && json.Unmarshal(body, &opts) == nil && opts.Preconditions.UID != "" && meta(o)["uid"] != opts.Preconditions.UID {
		status(w, 409, "Conflict")
		return
	}
	if fin, _ := meta(o)["finalizers"].([]any); len(fin) > 0 {
		if _, set := meta(o)["deletionTimestamp"]; !set {
			meta(o)["deletionTimestamp"] = time.Now().UTC().Format(time.RFC3339)
			s.bump(o)
			s.emit(plural, ns, "MODIFIED", o)
		}
		writeJSON(w, 200, deepCopy(o))
		return
	}
	delete(s.objs, k)
	s.bump(o)
	s.emit(plural, ns, "DELETED", o)
	s.collect(ns, meta(o)["uid"])
	writeJSON(w, 200, Object{"kind": "Status", "status": "Success"})
}

// collect removes the objects of a namespace that name the deleted object as an owner by uid, and theirs in turn: the garbage collection of the cluster (without
// finalizers: an owned object is removed at once). Callers hold s.mu.
func (s *Server) collect(ns string, uid any) {
	if uid == nil || uid == "" {
		return
	}
	for k, c := range s.objs {
		refs, _ := meta(c)["ownerReferences"].([]any)
		for _, r := range refs {
			if ref, ok := r.(map[string]any); ok && ref["uid"] == uid && meta(c)["namespace"] == ns {
				plural := strings.SplitN(k, "/", 2)[0]
				delete(s.objs, k)
				s.bump(c)
				s.emit(plural, ns, "DELETED", c)
				s.collect(ns, meta(c)["uid"])
				break
			}
		}
	}
}

func (s *Server) watch(w http.ResponseWriter, r *http.Request, plural, ns, since, selector string) {
	k := plural + "/" + ns
	s.mu.Lock()
	mode := s.gone[k]
	delete(s.gone, k)
	if s.kick == nil {
		s.kick = map[string]chan struct{}{}
	}
	if s.kick[k] == nil {
		s.kick[k] = make(chan struct{})
	}
	kick := s.kick[k]
	s.mu.Unlock()
	if mode == "http" {
		status(w, 410, "Expired")
		return
	}
	fl, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	enc := json.NewEncoder(w)
	switch mode {
	case "event":
		_ = enc.Encode(Object{"type": "ERROR", "object": Object{"kind": "Status", "code": 410, "reason": "Expired"}})
		return
	case "error":
		_ = enc.Encode(Object{"type": "ERROR", "object": Object{"kind": "Status", "code": 500, "reason": "InternalError"}})
		return
	case "cut":
		_, _ = w.Write([]byte(`{"type":"ADDED","object":{"metadata":{"na`))
		return
	}
	from, _ := strconv.Atoi(since)
	if fl != nil {
		fl.Flush()
	}
	for {
		s.mu.Lock()
		var batch []event
		// like the real watch cache: an object that stops matching the selector is sent as DELETED (the watcher must forget it), and an object that was never
		// shown is not. The whole history is walked, so that what matched before the watch began is known to have been shown.
		shown := map[string]bool{}
		for _, e := range s.events[k] {
			name, _ := meta(e.obj)["name"].(string)
			switch {
			case matches(e.obj, selector):
				shown[name] = e.typ != "DELETED"
				if e.rv > from {
					batch = append(batch, e)
				}
			case shown[name] && e.typ != "DELETED":
				shown[name] = false
				if e.rv > from {
					gone := e
					gone.typ = "DELETED"
					batch = append(batch, gone)
				}
			default:
				shown[name] = false
			}
		}
		s.mu.Unlock()
		for _, e := range batch {
			if enc.Encode(Object{"type": e.typ, "object": e.obj}) != nil {
				return
			}
			from = e.rv
		}
		if fl != nil {
			fl.Flush()
		}
		select {
		case <-r.Context().Done():
			return
		case <-kick:
			return
		case <-time.After(5 * time.Millisecond):
		}
	}
}
