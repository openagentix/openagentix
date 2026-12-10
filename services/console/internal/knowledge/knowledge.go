// Package knowledge reads what the Knowledge page shows from the knowledge base: collection names, document and chunk counts, the time of the
// last ingest, and where the graph is on, entity and relation counts with their type labels (ADR 0007, Amendment 2).
//
// The console has its own reader value for one route, GET /v1/stats of the knowledge base. That value opens nothing else there: not the MCP
// tools, not the admin API. The answer is decoded into the types below and copied field by field, so a field this package does not list never
// reaches the browser, whatever the other side sends. Names and labels are checked by shape, numbers are clamped, and the list is cut. Nothing
// here asks for, keeps or logs document text, chunk text, a title, a source address, an entity name or a search result.
package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

// Limits.
const (
	// MaxResponse is the largest answer of the knowledge base the console reads.
	MaxResponse = 2 << 20
	// MaxCollections is how many collections the console lists; more are cut and the answer says so.
	MaxCollections = 500
	// MaxTypes is how many type labels one list keeps.
	MaxTypes = 21
	maxToken = 4096
)

var (
	// nameRe is the collection name the knowledge base accepts.
	nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	// labelRe is a type or predicate label as the knowledge base sends it.
	labelRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
)

// The classes of failure. The text of an error never holds a word the other side sent.
var (
	// ErrNoValue: the console's value file is missing or empty, so no request was made.
	ErrNoValue = errors.New("the console has no value for the knowledge base")
	// ErrRefused: the knowledge base did not accept the console's value.
	ErrRefused = errors.New("the knowledge base refused the console's value")
	// ErrNoRoute: the knowledge base has no stats route (it is older, or the route is off).
	ErrNoRoute = errors.New("the knowledge base has no stats route")
	// ErrUnavailable: unreachable, a server error, or an answer that is not the contract.
	ErrUnavailable = errors.New("the knowledge base did not answer")
)

// TypeCount is one entity type or one relation predicate and how many there are.
type TypeCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// Collection is one row of the table.
type Collection struct {
	Name       string `json:"name"`
	Documents  int    `json:"documents"`
	Chunks     int    `json:"chunks"`
	LastIngest string `json:"lastIngest"` // RFC 3339, or empty
}

// Jobs counts extraction jobs of one collection's graph.
type Jobs struct {
	Pending int `json:"pending"`
	Done    int `json:"done"`
	Failed  int `json:"failed"`
}

// GraphCollection is the graph of one collection.
type GraphCollection struct {
	Name      string `json:"name"`
	Entities  int    `json:"entities"`
	Relations int    `json:"relations"`
	Jobs      Jobs   `json:"jobs"`
	// Schema: the collection has a declared graph schema (ADR 0030). Labels are listed only then; without one they are free text that a model chose.
	Schema        bool        `json:"schema"`
	EntityTypes   []TypeCount `json:"entityTypes"`
	RelationTypes []TypeCount `json:"relationTypes"`
}

// Graph is the graph part. Enabled is false where the knowledge base runs without a graph.
type Graph struct {
	Enabled     bool              `json:"enabled"`
	Collections []GraphCollection `json:"collections"`
}

// Overview is GET /api/v1/knowledge. Configured is false when the console was not told where the knowledge base is; then everything else is empty.
type Overview struct {
	Configured  bool         `json:"configured"`
	Demo        bool         `json:"demo"`
	Truncated   bool         `json:"truncated"`
	Collections []Collection `json:"collections"`
	Graph       Graph        `json:"graph"`
}

// Source is what the server needs. A nil Source means "not configured".
type Source interface {
	Knowledge(ctx context.Context) (Overview, error)
}

// KB reads the knowledge base over HTTP.
type KB struct {
	URL       string // base URL, no path
	TokenFile string // the console's reader value, read again on every call
	Timeout   time.Duration
	HTTP      *http.Client // nil: a client with Timeout
}

type wireCollection struct {
	Name       string `json:"name"`
	Documents  int    `json:"documents"`
	Chunks     int    `json:"chunks"`
	LastIngest string `json:"lastIngest"`
}

type wireGraph struct {
	Name      string `json:"name"`
	Entities  int    `json:"entities"`
	Relations int    `json:"relations"`
	Schema    bool   `json:"schema"`
	Jobs      struct {
		Pending int `json:"pending"`
		Done    int `json:"done"`
		Failed  int `json:"failed"`
	} `json:"jobs"`
	EntityTypes   []TypeCount `json:"entityTypes"`
	RelationTypes []TypeCount `json:"relationTypes"`
}

type wire struct {
	Collections []wireCollection `json:"collections"`
	Graph       struct {
		Enabled     bool        `json:"enabled"`
		Collections []wireGraph `json:"collections"`
	} `json:"graph"`
}

func (k *KB) value() (string, error) {
	b, err := os.ReadFile(k.TokenFile)
	if err != nil || len(b) > maxToken {
		return "", ErrNoValue
	}
	v := strings.TrimSpace(string(b))
	if v == "" {
		return "", ErrNoValue
	}
	return v, nil
}

// Knowledge reads the overview.
func (k *KB) Knowledge(ctx context.Context) (Overview, error) {
	v, err := k.value()
	if err != nil {
		return Overview{}, err
	}
	timeout := k.Timeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(k.URL, "/")+"/v1/stats", nil)
	if err != nil {
		return Overview{}, ErrUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+v)
	req.Header.Set("Accept", "application/json")
	hc := k.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return Overview{}, fmt.Errorf("%w: %v", ErrUnavailable, ctx.Err())
		}
		return Overview{}, fmt.Errorf("%w: the request failed", ErrUnavailable)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return Overview{}, ErrRefused
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed || resp.StatusCode == http.StatusNotImplemented:
		return Overview{}, ErrNoRoute
	case resp.StatusCode != http.StatusOK:
		return Overview{}, fmt.Errorf("%w: HTTP %d", ErrUnavailable, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponse+1))
	if err != nil || len(raw) > MaxResponse {
		return Overview{}, fmt.Errorf("%w: the answer is unreadable or too large", ErrUnavailable)
	}
	var w wire
	if err := json.Unmarshal(raw, &w); err != nil {
		return Overview{}, fmt.Errorf("%w: the answer is not the stats contract", ErrUnavailable)
	}
	return build(w), nil
}

func nonNeg(n int) int {
	if n < 0 {
		return 0
	}
	return n
}

func build(w wire) Overview {
	o := Overview{Configured: true, Collections: []Collection{}, Graph: Graph{Enabled: w.Graph.Enabled, Collections: []GraphCollection{}}}
	for _, c := range w.Collections {
		if !nameRe.MatchString(c.Name) {
			continue
		}
		if len(o.Collections) >= MaxCollections {
			o.Truncated = true
			break
		}
		li := ""
		if t, err := time.Parse(time.RFC3339, c.LastIngest); err == nil {
			li = t.UTC().Format(time.RFC3339)
		}
		o.Collections = append(o.Collections, Collection{Name: c.Name, Documents: nonNeg(c.Documents), Chunks: nonNeg(c.Chunks), LastIngest: li})
	}
	if !w.Graph.Enabled {
		return o
	}
	for _, g := range w.Graph.Collections {
		if !nameRe.MatchString(g.Name) {
			continue
		}
		if len(o.Graph.Collections) >= MaxCollections {
			o.Truncated = true
			break
		}
		gc := GraphCollection{
			Name: g.Name, Entities: nonNeg(g.Entities), Relations: nonNeg(g.Relations), Schema: g.Schema,
			Jobs:        Jobs{Pending: nonNeg(g.Jobs.Pending), Done: nonNeg(g.Jobs.Done), Failed: nonNeg(g.Jobs.Failed)},
			EntityTypes: []TypeCount{}, RelationTypes: []TypeCount{},
		}
		if g.Schema { // a label of a collection without a declared schema is never shown, whatever is sent
			gc.EntityTypes, gc.RelationTypes = labels(g.EntityTypes), labels(g.RelationTypes)
		}
		o.Graph.Collections = append(o.Graph.Collections, gc)
	}
	return o
}

// labels keeps the entries whose name has the shape of a type label, copies only name and count, and cuts the list.
func labels(in []TypeCount) []TypeCount {
	out := make([]TypeCount, 0, len(in))
	for _, t := range in {
		if !labelRe.MatchString(t.Name) {
			continue
		}
		if len(out) >= MaxTypes {
			break
		}
		out = append(out, TypeCount{Name: t.Name, Count: nonNeg(t.Count)})
	}
	return out
}
