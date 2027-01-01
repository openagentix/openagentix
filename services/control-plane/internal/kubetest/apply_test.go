package kubetest

import (
	"bufio"
	"context"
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
