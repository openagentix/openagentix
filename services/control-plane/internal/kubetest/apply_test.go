package kubetest

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func applyTo(t *testing.T, s *Server, path, body string) {
	t.Helper()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPatch, s.URL+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/apply-patch+yaml")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		t.Fatalf("apply: %d", resp.StatusCode)
	}
}

// A second apply keeps what the API server stamped (uid, creation time, generation): a real server never loses them, and a test of an in-place update
// depends on it.
func TestASecondApplyKeepsTheUid(t *testing.T) {
	s := New()
	defer s.Close()
	const path = "/apis/g.example/v1/namespaces/ns/things/a"
	applyTo(t, s, path, `{"metadata":{"name":"a","namespace":"ns","labels":{"x":"1"}},"spec":{"v":1}}`)
	first, _ := s.Get("things", "ns", "a")
	applyTo(t, s, path, `{"metadata":{"name":"a","namespace":"ns","labels":{"x":"1"}},"spec":{"v":2}}`)
	second, _ := s.Get("things", "ns", "a")
	m1, m2 := meta(first), meta(second)
	for _, f := range []string{"uid", "creationTimestamp"} {
		if m1[f] == nil || m1[f] != m2[f] {
			t.Errorf("%s: %v then %v", f, m1[f], m2[f])
		}
	}
}

// A watch with a label selector delivers only the objects that carry the label, as the API server does.
func TestAWatchHonoursTheLabelSelector(t *testing.T) {
	s := New()
	defer s.Close()
	s.Seed("things", Object{"metadata": Object{"namespace": "ns", "name": "mine", "labels": Object{"owner": "me"}}})
	s.Seed("things", Object{"metadata": Object{"namespace": "ns", "name": "other"}})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, s.URL+"/apis/g.example/v1/namespaces/ns/things?watch=true&resourceVersion=0&labelSelector=owner%3Dme", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	var seen []string
	for end := time.After(400 * time.Millisecond); ; {
		select {
		case l := <-lines:
			seen = append(seen, l)
			continue
		case <-end:
		}
		break
	}
	for _, l := range seen {
		if strings.Contains(l, `"other"`) {
			t.Fatalf("the watch delivered an object without the label: %s", l)
		}
	}
	if len(seen) == 0 || !strings.Contains(seen[0], `"mine"`) {
		t.Fatalf("the watch did not deliver the labelled object: %v", seen)
	}
}

// An object that stops matching the label selector reaches the watcher as DELETED, as it does on a real API server, so that a cache drops it.
func TestAnObjectThatLeavesTheSelectorIsSentAsDeleted(t *testing.T) {
	s := New()
	defer s.Close()
	s.Seed("networkpolicies", Object{"metadata": Object{"namespace": "ns", "name": "a", "labels": Object{"mine": "yes"}}})
	s.Seed("networkpolicies", Object{"metadata": Object{"namespace": "ns", "name": "b", "labels": Object{"other": "yes"}}})
	req, _ := http.NewRequest("GET", s.URL+"/apis/networking.k8s.io/v1/namespaces/ns/networkpolicies?watch=true&labelSelector=mine%3Dyes&resourceVersion=0", nil)
	resp, err := s.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	s.Modify("networkpolicies", "ns", "a", func(o Object) { delete(o["metadata"].(map[string]any)["labels"].(map[string]any), "mine") })
	s.Modify("networkpolicies", "ns", "b", func(o Object) { o["metadata"].(map[string]any)["labels"].(map[string]any)["x"] = "y" })
	dec := json.NewDecoder(resp.Body)
	var got []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 2; i++ {
			var e struct {
				Type   string
				Object map[string]any
			}
			if dec.Decode(&e) != nil {
				return
			}
			got = append(got, e.Type+" "+e.Object["metadata"].(map[string]any)["name"].(string))
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
	if len(got) != 2 || got[0] != "ADDED a" || got[1] != "DELETED a" {
		t.Fatalf("a is added and then deleted, and b (never shown) is not mentioned: %v", got)
	}
}

// Deleting an object removes the objects that name it as an owner by uid, as the cluster's garbage collection does (a child whose owner reference names another
// uid, or none, stays). The registry gateway tests rely on it: the controller deletes a gateway and the cluster removes the children.
func TestDeleteRemovesTheObjectsOwnedByUID(t *testing.T) {
	s := New()
	defer s.Close()
	owner := s.Seed("owners", Object{"metadata": Object{"namespace": "ns", "name": "o"}})
	uid := meta(owner)["uid"]
	s.Seed("things", Object{"metadata": Object{"namespace": "ns", "name": "child", "ownerReferences": []any{map[string]any{"kind": "Owner", "name": "o", "uid": uid}}}})
	s.Seed("things", Object{"metadata": Object{"namespace": "ns", "name": "stranger", "ownerReferences": []any{map[string]any{"kind": "Owner", "name": "o", "uid": "another-uid"}}}})
	s.Seed("things", Object{"metadata": Object{"namespace": "ns", "name": "free"}})
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodDelete, s.URL+"/apis/g.example/v1/namespaces/ns/owners/o", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if _, ok := s.Get("things", "ns", "child"); ok {
		t.Errorf("the child of the deleted owner is still there")
	}
	for _, n := range []string{"stranger", "free"} {
		if _, ok := s.Get("things", "ns", n); !ok {
			t.Errorf("%s was removed, and it is not owned by the deleted object", n)
		}
	}
}
