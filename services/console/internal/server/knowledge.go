package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/openagentix/openagentix/services/console/internal/knowledge"
)

// knowledge answers GET /api/v1/knowledge: collection names, document and chunk counts, the time of the last ingest, and graph counts with type
// labels. It takes no input at all (the knowledge base's route is fixed in package knowledge), so nothing the browser sends reaches the knowledge
// base. Nothing a document or a chunk says is read, so there is nothing to hide in viewer mode: every role may read it.
func (s *Server) knowledge(w http.ResponseWriter, r *http.Request, _ *call) {
	if s.o.Knowledge == nil {
		writeJSON(w, 200, knowledge.Overview{Demo: s.o.Demo, Collections: []knowledge.Collection{}, Graph: knowledge.Graph{Collections: []knowledge.GraphCollection{}}})
		return
	}
	o, err := s.o.Knowledge.Knowledge(r.Context())
	if err != nil {
		s.knowledgeErr(w, r, err)
		return
	}
	o.Demo = s.o.Demo
	writeJSON(w, 200, o)
}

// knowledgeErr gives each failure one plain sentence and the request id. The detail, which can name an address, goes to the log only.
func (s *Server) knowledgeErr(w http.ResponseWriter, r *http.Request, err error) {
	rid, _ := r.Context().Value(ridKey{}).(string)
	s.o.Log.Warn("knowledge base", "request_id", rid, "err", err)
	switch {
	case errors.Is(err, context.Canceled):
		writeErr(w, 499, "canceled", "The request was canceled.")
	case errors.Is(err, knowledge.ErrRefused):
		writeErr(w, http.StatusBadGateway, "knowledge_refused", "The knowledge base did not accept the console's credentials. Check that console.knowledge.enabled is set and that install.sh ran after it. Request id: "+rid+".")
	case errors.Is(err, knowledge.ErrNoRoute):
		writeErr(w, http.StatusBadGateway, "knowledge_no_route", "The knowledge base has no statistics route. It needs the console's reader value (console.knowledge.enabled) and a version that has the route. Request id: "+rid+".")
	case errors.Is(err, knowledge.ErrNoValue):
		writeErr(w, http.StatusServiceUnavailable, "knowledge_not_ready", "The console has no value for the knowledge base yet. install.sh creates it. Request id: "+rid+".")
	default:
		writeErr(w, http.StatusServiceUnavailable, "knowledge_unavailable", "The knowledge base did not answer. Check that it is running. Request id: "+rid+".")
	}
}
