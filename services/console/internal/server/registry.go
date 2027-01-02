package server

import (
	"net/http"

	"github.com/openagentix/openagentix/services/console/internal/backend"
	"github.com/openagentix/openagentix/services/console/internal/registry"
)

// The registry routes (ADR 0033, Amendment 13) are read-only. They show what the registry controller decided: no route creates, changes or decides
// anything, and no route judges an approval. The namespace, item and version are checked against the name rules before they reach a request path,
// the namespace must be one the registry serves (a namespace that is not served is refused, not answered with an empty list), and every list is
// paged on the server with limit and continue. See package registry for what one request reads.

func (s *Server) regInfo(w http.ResponseWriter, r *http.Request) (registry.Info, bool) {
	if s.o.Registry == nil {
		return registry.Info{Namespaces: []string{}, DefaultLimit: registry.DefaultLimit, MaxLimit: registry.MaxLimit, Demo: s.o.Demo}, true
	}
	info, err := s.o.Registry.Info(r.Context())
	if err != nil {
		s.backendErr(w, r, err)
		return info, false
	}
	info.Demo = s.o.Demo
	return info, true
}

func (s *Server) registryInfo(w http.ResponseWriter, r *http.Request, _ *call) {
	if info, ok := s.regInfo(w, r); ok {
		writeJSON(w, 200, info)
	}
}

// regArgs reads the path and the paging of a registry route. It answers the error itself and reports false.
func (s *Server) regArgs(w http.ResponseWriter, r *http.Request, paged bool) (k registry.Kind, p registry.Page, ok bool) {
	k, known := registry.ParseKind(r.PathValue("kind"))
	if !known {
		writeErr(w, http.StatusNotFound, "not_found", "There is no such registry kind. Use toolservers or toolprofiles.")
		return
	}
	if paged {
		var be *backend.Error
		if p, be = registry.ParsePage(r.URL.Query().Get("limit"), r.URL.Query().Get("continue")); be != nil {
			writeErr(w, be.Status, be.Code, be.Message)
			return
		}
	}
	return k, p, true
}

// regOff answers a route that needs the registry when it is not configured.
func (s *Server) regOff(w http.ResponseWriter, r *http.Request) bool {
	if s.o.Registry != nil {
		return false
	}
	writeErr(w, http.StatusNotFound, "registry_off", "The registry is not turned on. Set controlPlane.registry.enabled in chart values.")
	return true
}

func (s *Server) registryItems(w http.ResponseWriter, r *http.Request, _ *call) {
	k, p, ok := s.regArgs(w, r, true)
	if !ok {
		return
	}
	info, ok := s.regInfo(w, r)
	if !ok {
		return
	}
	if !info.Configured {
		writeJSON(w, 200, registry.ItemList{Kind: k, Items: []registry.Item{}})
		return
	}
	ns := r.URL.Query().Get("namespace")
	if ns == "" {
		ns = info.PlatformNamespace
	}
	l, err := s.o.Registry.Items(r.Context(), k, ns, p)
	if err != nil {
		s.backendErr(w, r, err)
		return
	}
	writeJSON(w, 200, l)
}

func (s *Server) registryItem(w http.ResponseWriter, r *http.Request, _ *call) {
	k, _, ok := s.regArgs(w, r, false)
	if !ok || s.regOff(w, r) {
		return
	}
	it, err := s.o.Registry.Item(r.Context(), k, r.PathValue("namespace"), r.PathValue("item"))
	if err != nil {
		s.backendErr(w, r, err)
		return
	}
	writeJSON(w, 200, it)
}

func (s *Server) registryVersions(w http.ResponseWriter, r *http.Request, _ *call) {
	k, p, ok := s.regArgs(w, r, true)
	if !ok || s.regOff(w, r) {
		return
	}
	l, err := s.o.Registry.Versions(r.Context(), k, r.PathValue("namespace"), r.PathValue("item"), p)
	if err != nil {
		s.backendErr(w, r, err)
		return
	}
	writeJSON(w, 200, l)
}

func (s *Server) registryVersion(w http.ResponseWriter, r *http.Request, _ *call) {
	k, _, ok := s.regArgs(w, r, false)
	if !ok || s.regOff(w, r) {
		return
	}
	d, err := s.o.Registry.Version(r.Context(), k, r.PathValue("namespace"), r.PathValue("item"), r.PathValue("version"))
	if err != nil {
		s.backendErr(w, r, err)
		return
	}
	writeJSON(w, 200, d)
}

func (s *Server) registryUsers(w http.ResponseWriter, r *http.Request, _ *call) {
	k, p, ok := s.regArgs(w, r, true)
	if !ok || s.regOff(w, r) {
		return
	}
	l, err := s.o.Registry.Users(r.Context(), k, r.PathValue("namespace"), r.PathValue("item"), r.PathValue("version"), p)
	if err != nil {
		s.backendErr(w, r, err)
		return
	}
	writeJSON(w, 200, l)
}
