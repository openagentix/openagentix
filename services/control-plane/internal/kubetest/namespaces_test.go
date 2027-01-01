package kubetest

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func get(t *testing.T, s *Server, path string) (int, string) {
	t.Helper()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, s.URL+path, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// A cluster-scoped GET of one Namespace by name is answered from what the test seeded, and a name that was not seeded is a 404. Nothing else of the
// namespaces path is answered: a list or a watch of namespaces is a 404 here, so a controller that asked for one fails its test.
func TestAClusterScopedGetOfANamespaceByName(t *testing.T) {
	s := New()
	defer s.Close()
	s.SeedNamespace("team-a", "Active")
	s.SeedNamespace("team-b", "Terminating")
	if code, body := get(t, s, "/api/v1/namespaces/team-a"); code != 200 || !strings.Contains(body, `"phase":"Active"`) {
		t.Fatalf("%d %s", code, body)
	}
	if code, body := get(t, s, "/api/v1/namespaces/team-b"); code != 200 || !strings.Contains(body, `"phase":"Terminating"`) || !strings.Contains(body, "deletionTimestamp") {
		t.Fatalf("%d %s", code, body)
	}
	if code, _ := get(t, s, "/api/v1/namespaces/gone"); code != 404 {
		t.Fatalf("a namespace that does not exist is a 404, got %d", code)
	}
	if code, _ := get(t, s, "/api/v1/namespaces"); code != 404 {
		t.Fatalf("a list of namespaces is not answered, got %d", code)
	}
	if code, _ := get(t, s, "/api/v1/namespaces?watch=true"); code != 404 {
		t.Fatalf("a watch of namespaces is not answered, got %d", code)
	}
	if n := len(s.Matching("GET", "")); n != 5 {
		t.Fatalf("every request is in the log: %d", n)
	}
	s.DeleteNamespaceObject("team-a")
	if code, _ := get(t, s, "/api/v1/namespaces/team-a"); code != 404 {
		t.Fatalf("a deleted namespace is a 404, got %d", code)
	}
}
