package kube_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/kubetest"
)

var defs = kube.Resource{Group: "openagentix.io", Version: "v1alpha1", Plural: "agentdefinitions", Namespaced: true}
var secrets = kube.Resource{Version: "v1", Plural: "secrets", Namespaced: true}

func newClient(t *testing.T, s *kubetest.Server) *kube.Client {
	t.Helper()
	c := kube.New(s.URL, s.Client(), func() (string, error) { return "tok-1", nil })
	return c
}

func def(name string) kubetest.Object {
	return kubetest.Object{"apiVersion": "openagentix.io/v1alpha1", "kind": "AgentDefinition",
		"metadata": kubetest.Object{"name": name, "namespace": "kagent"}, "spec": kubetest.Object{"model": "m"}}
}

func TestGetListSendBearerAndSelector(t *testing.T) {
	s := kubetest.New()
	defer s.Close()
	a := def("a")
	a["metadata"].(kubetest.Object)["labels"] = kubetest.Object{"k": "v"}
	s.Seed("agentdefinitions", a)
	s.Seed("agentdefinitions", def("b"))
	c := newClient(t, s)
	ctx := context.Background()
	got, err := c.Get(ctx, defs, "kagent", "a")
	if err != nil || got["metadata"].(map[string]any)["name"] != "a" {
		t.Fatalf("%v %v", got, err)
	}
	items, rv, err := c.List(ctx, defs, "kagent", "k=v")
	if err != nil || len(items) != 1 || rv == "" {
		t.Fatalf("%v %q %v", items, rv, err)
	}
	if _, err := c.Get(ctx, defs, "kagent", "none"); !kube.IsNotFound(err) {
		t.Fatalf("want NotFound, got %v", err)
	}
}

func TestTokenIsReadOnEveryRequest(t *testing.T) {
	s := kubetest.New()
	defer s.Close()
	n := 0
	seen := []string{}
	srv := s.Server
	c := kube.New(srv.URL, srv.Client(), func() (string, error) { n++; return "tok-" + string(rune('0'+n)), nil })
	s.Intercept = func(r kubetest.Request) (int, any, bool) {
		return 200, map[string]any{"items": []any{}, "metadata": map[string]any{}}, true
	}
	_ = seen
	for range 3 {
		if _, _, err := c.List(context.Background(), defs, "kagent", ""); err != nil {
			t.Fatal(err)
		}
	}
	if n != 3 {
		t.Fatalf("token read %d times, want once per request", n)
	}
}

func TestTokenFileReread(t *testing.T) {
	p := filepath.Join(t.TempDir(), "token")
	_ = os.WriteFile(p, []byte("one\n"), 0o600)
	f := kube.FileToken(p)
	if v, _ := f(); v != "one" {
		t.Fatal(v)
	}
	_ = os.WriteFile(p, []byte("two\n"), 0o600)
	if v, _ := f(); v != "two" {
		t.Fatal(v)
	}
}

func TestApplySendsServerSideApplyBody(t *testing.T) {
	s := kubetest.New()
	defer s.Close()
	c := newClient(t, s)
	obj := kubetest.Object{"apiVersion": "api.kagent.dev/v1alpha3", "kind": "Harness", "metadata": kubetest.Object{"name": "x-harness", "namespace": "kagent"}, "spec": kubetest.Object{"a": "b"}}
	res := kube.Resource{Group: "api.kagent.dev", Version: "v1alpha3", Plural: "harnesses", Namespaced: true}
	if err := c.Apply(context.Background(), res, "kagent", "x-harness", obj); err != nil {
		t.Fatal(err)
	}
	reqs := s.Matching("PATCH", "/apis/api.kagent.dev/v1alpha3/namespaces/kagent/harnesses/x-harness")
	if len(reqs) != 1 {
		t.Fatalf("%v", s.Requests())
	}
	r := reqs[0]
	if r.ContentType != "application/apply-patch+yaml" || !strings.Contains(r.Query, "fieldManager=openagentix-control-plane") || !strings.Contains(r.Query, "force=true") {
		t.Fatalf("%+v", r)
	}
	var sent map[string]any
	if err := json.Unmarshal(r.Body, &sent); err != nil || sent["kind"] != "Harness" {
		t.Fatalf("body %s", r.Body)
	}
}

func TestPatchStatusIsMergePatchOnSubresource(t *testing.T) {
	s := kubetest.New()
	defer s.Close()
	s.Seed("agentdefinitions", def("a"))
	c := newClient(t, s)
	if err := c.PatchMerge(context.Background(), defs, "kagent", "a", "status", map[string]any{"status": map[string]any{"gatewayUserId": "a"}}); err != nil {
		t.Fatal(err)
	}
	r := s.Matching("PATCH", "/agentdefinitions/a/status")
	if len(r) != 1 || r[0].ContentType != "application/merge-patch+json" {
		t.Fatalf("%+v", s.Requests())
	}
	got, _ := s.Get("agentdefinitions", "kagent", "a")
	if got["status"].(map[string]any)["gatewayUserId"] != "a" {
		t.Fatalf("%v", got)
	}
}

func TestCreateConflictAndDelete(t *testing.T) {
	s := kubetest.New()
	defer s.Close()
	c := newClient(t, s)
	sec := kubetest.Object{"apiVersion": "v1", "kind": "Secret", "metadata": kubetest.Object{"name": "x"}}
	if _, err := c.Create(context.Background(), secrets, "kagent", sec); err != nil {
		t.Fatal(err)
	}
	_, err := c.Create(context.Background(), secrets, "kagent", sec)
	if !kube.IsConflict(err) {
		t.Fatalf("want conflict, got %v", err)
	}
	if err := c.Delete(context.Background(), secrets, "kagent", "x"); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(context.Background(), secrets, "kagent", "x"); !kube.IsNotFound(err) {
		t.Fatalf("want NotFound, got %v", err)
	}
}

func TestErrorsCarryStatusAndReasonOnly(t *testing.T) {
	s := kubetest.New()
	defer s.Close()
	c := newClient(t, s)
	_, err := c.Get(context.Background(), defs, "kagent", "none")
	var e *kube.Error
	if !errors.As(err, &e) || e.Code != 404 || e.Reason != "NotFound" {
		t.Fatalf("%v", err)
	}
	if strings.Contains(err.Error(), "fake message") {
		t.Fatalf("error text repeats the API's message: %q", err)
	}
}

func TestUpdateRoundTrip(t *testing.T) {
	s := kubetest.New()
	defer s.Close()
	s.Seed("agentdefinitions", def("a"))
	c := newClient(t, s)
	o, _ := c.Get(context.Background(), defs, "kagent", "a")
	o["metadata"].(map[string]any)["finalizers"] = []any{"f"}
	out, err := c.Update(context.Background(), defs, "kagent", "a", o)
	if err != nil {
		t.Fatal(err)
	}
	if out["metadata"].(map[string]any)["finalizers"].([]any)[0] != "f" {
		t.Fatalf("%v", out)
	}
	// stale resourceVersion: conflict
	if _, err := c.Update(context.Background(), defs, "kagent", "a", o); !kube.IsConflict(err) {
		t.Fatalf("want conflict on a stale update, got %v", err)
	}
}

func collect(t *testing.T, st *kube.Stream, n int) []kube.Event {
	t.Helper()
	var out []kube.Event
	for len(out) < n {
		e, err := st.Next()
		if err != nil {
			t.Fatalf("after %d events: %v", len(out), err)
		}
		out = append(out, e)
	}
	return out
}

func TestWatchResumesByResourceVersion(t *testing.T) {
	s := kubetest.New()
	defer s.Close()
	s.Seed("agentdefinitions", def("a"))
	c := newClient(t, s)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, rv, _ := c.List(ctx, defs, "kagent", "")
	st, err := c.Watch(ctx, defs, "kagent", rv)
	if err != nil {
		t.Fatal(err)
	}
	s.Seed("agentdefinitions", def("b"))
	ev := collect(t, st, 1)
	if ev[0].Type != "ADDED" || ev[0].Object["metadata"].(map[string]any)["name"] != "b" {
		t.Fatalf("only events after the list's version arrive: %+v", ev)
	}
	if ev[0].ResourceVersion() == "" {
		t.Fatal("event has a resourceVersion")
	}
	if !strings.Contains(s.Matching("GET", "agentdefinitions")[len(s.Matching("GET", "agentdefinitions"))-1].Query, "resourceVersion="+rv) {
		t.Fatal("watch must send the resourceVersion")
	}
}

func TestWatchGoneBothWays(t *testing.T) {
	for _, mode := range []string{"http", "event"} {
		t.Run(mode, func(t *testing.T) {
			s := kubetest.New()
			defer s.Close()
			c := newClient(t, s)
			s.GoneNextWatch("agentdefinitions", "kagent", mode)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			st, err := c.Watch(ctx, defs, "kagent", "1")
			if err == nil {
				_, err = st.Next()
			}
			if !errors.Is(err, kube.ErrGone) {
				t.Fatalf("want ErrGone, got %v", err)
			}
		})
	}
}

func TestUnreachableServerErrorHasNoURLQuery(t *testing.T) {
	c := kube.New("http://127.0.0.1:1", http.DefaultClient, func() (string, error) { return "tok", nil })
	_, err := c.Get(context.Background(), defs, "kagent", "a")
	if err == nil || strings.Contains(err.Error(), "tok") {
		t.Fatalf("%v", err)
	}
}

func TestListPagesWithLimitAndContinue(t *testing.T) {
	s := kubetest.New()
	defer s.Close()
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		s.Seed("agentdefinitions", def(n))
	}
	old := kube.ListPageSize
	kube.ListPageSize = 2
	defer func() { kube.ListPageSize = old }()
	items, rv, err := newClient(t, s).List(context.Background(), defs, "kagent", "")
	if err != nil || len(items) != 5 || rv == "" {
		t.Fatalf("%d items, rv %q, err %v", len(items), rv, err)
	}
	reqs := s.Matching("GET", "/agentdefinitions")
	if len(reqs) != 3 {
		t.Fatalf("want 3 pages, got %d requests", len(reqs))
	}
	for _, r := range reqs {
		if !strings.Contains(r.Query, "limit=2") {
			t.Fatalf("every page must carry the limit: %q", r.Query)
		}
	}
	if !strings.Contains(reqs[1].Query, "continue=") {
		t.Fatalf("second page must continue: %q", reqs[1].Query)
	}
}

func TestListRefusesMoreThanTheCap(t *testing.T) {
	s := kubetest.New()
	defer s.Close()
	s.Intercept = func(r kubetest.Request) (int, any, bool) {
		items := make([]any, 5000)
		for i := range items {
			items[i] = map[string]any{"metadata": map[string]any{"name": "x"}}
		}
		return 200, map[string]any{"items": items, "metadata": map[string]any{"continue": "more", "resourceVersion": "1"}}, true
	}
	if _, _, err := newClient(t, s).List(context.Background(), defs, "kagent", ""); err == nil {
		t.Fatal("an endless list must end in an error")
	}
}

func TestFakeServerSideApplyRemovesFieldsNoLongerSent(t *testing.T) {
	s := kubetest.New()
	defer s.Close()
	c := newClient(t, s)
	res := kube.Resource{Group: "g", Version: "v1", Plural: "things", Namespaced: true}
	mk := func(spec kubetest.Object) kubetest.Object {
		return kubetest.Object{"apiVersion": "g/v1", "kind": "Thing", "metadata": kubetest.Object{"name": "t", "namespace": "kagent"}, "spec": spec}
	}
	ctx := context.Background()
	_ = c.Apply(ctx, res, "kagent", "t", mk(kubetest.Object{"a": "1", "nested": kubetest.Object{"x": "1", "y": "2"}}))
	_ = c.Apply(ctx, res, "kagent", "t", mk(kubetest.Object{"nested": kubetest.Object{"x": "1"}}))
	o, _ := s.Get("things", "kagent", "t")
	spec := o["spec"].(map[string]any)
	if _, ok := spec["a"]; ok {
		t.Fatalf("a field no longer sent must be removed: %v", spec)
	}
	if _, ok := spec["nested"].(map[string]any)["y"]; ok {
		t.Fatalf("a nested field no longer sent must be removed: %v", spec)
	}
}

// ListAll reads every page, up to a bound the caller names and with a page size the caller names: the registry lists need more than the 10,000 of List.
func TestListAllTakesItsOwnPageSizeAndBound(t *testing.T) {
	s := kubetest.New()
	defer s.Close()
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		s.Seed("agentdefinitions", def(n))
	}
	c := newClient(t, s)
	items, _, err := c.ListAll(context.Background(), defs, "kagent", "", 2, 5)
	if err != nil || len(items) != 5 {
		t.Fatalf("%d items, err %v", len(items), err)
	}
	if reqs := s.Matching("GET", "/agentdefinitions"); len(reqs) != 3 || !strings.Contains(reqs[0].Query, "limit=2") {
		t.Fatalf("pages of 2: %v", reqs)
	}
	if _, _, err := c.ListAll(context.Background(), defs, "kagent", "", 2, 4); err == nil {
		t.Fatal("a list over the bound must fail, never be cut short")
	}
}

// A refusal by one of the chart's own admission policies names the policy's sentence, and nothing else of the API's message: the sentence is static text of the
// chart (internal/kube/denials.txt, the same set as the chart, checked in hack/ci/guardtest), so it holds no object data. Any other text, of another policy,
// a webhook, a schema error or a quoted field value, is never repeated, even when it carries the same words.
func TestAnAdmissionRefusalNamesOnlyASentenceOfTheChartsOwnPolicies(t *testing.T) {
	msg := func(m string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{"kind": "Status", "reason": "Invalid", "code": 422, "message": m})
		}
	}
	apply := func(m string) string {
		srv := httptest.NewServer(msg(m))
		defer srv.Close()
		c := kube.New(srv.URL, srv.Client(), func() (string, error) { return "tok", nil })
		_, err := c.Get(context.Background(), defs, "kagent", "a")
		return err.Error()
	}
	sentences := kube.ChartDenials()
	if len(sentences) < 15 {
		t.Fatalf("the chart's sentences are not loaded: %d", len(sentences))
	}
	first := sentences[0]
	if got := apply(`virtualmcpservers.toolhive.stacklok.dev "x" is invalid: : ValidatingAdmissionPolicy 'openagentix-control-plane-guard-registry-gateway' with binding 'openagentix-control-plane-guard-registry-gateway' denied request: ` + first); !strings.HasSuffix(got, "422 Invalid: "+first) {
		t.Fatalf("a sentence of the chart is repeated: %q", got)
	}
	for _, m := range []string{
		`secrets "k" is forbidden: ValidatingAdmissionPolicy 'vendor-policy' with binding 'vb' denied request: value was CANARY-re461b`,
		`agents.kagent.dev "a" is invalid: spec.description: Invalid value: "ValidatingAdmissionPolicy 'x' denied request: CANARY-re461b": too long`,
		`admission webhook "w.example.invalid" denied the request: ValidatingAdmissionPolicy 'y' denied request: CANARY-re461b`,
		`x is invalid: : ValidatingAdmissionPolicy 'openagentix-control-plane-guard-registry-gateway' with binding 'b' denied request: ` + first + ` CANARY-re461b`,
		`x is invalid: : ValidatingAdmissionPolicy 'openagentix-control-plane-guard-registry-gateway' with binding 'b' denied request: CANARY-re461b ` + first,
		`the object "secret-value-xyz" is invalid`,
		// a policy that is not the chart's whose message ends with a sentence of the chart: only the policy name tells them apart
		`secrets "k" is forbidden: ValidatingAdmissionPolicy 'vendor-policy' with binding 'vb' denied request: ` + first,
	} {
		if got := apply(m); strings.Contains(got, "CANARY") || strings.Contains(got, "secret-value-xyz") || strings.HasSuffix(got, first) || !strings.HasSuffix(got, "422 Invalid") {
			t.Errorf("foreign text is not repeated: %q", got)
		}
	}
}

// ListNamed asks the API server for one name with a field selector and no label selector, so that an object of anyone is seen; it needs the list right only.
func TestListNamedSendsAFieldSelectorAndNoLabelSelector(t *testing.T) {
	s := kubetest.New()
	defer s.Close()
	c := newClient(t, s)
	res := kube.Resource{Version: "v1", Plural: "serviceaccounts", Kind: "ServiceAccount", Namespaced: true}
	s.Seed("serviceaccounts", kubetest.Object{"metadata": kubetest.Object{"namespace": "t", "name": "a"}})
	s.Seed("serviceaccounts", kubetest.Object{"metadata": kubetest.Object{"namespace": "t", "name": "b", "labels": kubetest.Object{"x": "y"}}})
	got, err := c.ListNamed(context.Background(), res, "t", "b")
	if err != nil || len(got) != 1 || kube.Meta(got[0]).String("name") != "b" {
		t.Fatalf("%v %v", got, err)
	}
	if none, err := c.ListNamed(context.Background(), res, "t", "zz"); err != nil || len(none) != 0 {
		t.Fatalf("%v %v", none, err)
	}
	for _, r := range s.Matching("GET", "/api/v1/namespaces/t/serviceaccounts") {
		if !strings.Contains(r.Query, "fieldSelector=metadata.name%3D") || strings.Contains(r.Query, "labelSelector") {
			t.Errorf("%s", r.Query)
		}
	}
}

// ApplyObject gives back the object the API server kept, and DeleteUID removes an object only while it has the uid.
func TestApplyObjectReturnsTheUidAndDeleteUIDChecksIt(t *testing.T) {
	s := kubetest.New()
	defer s.Close()
	c := newClient(t, s)
	res := kube.Resource{Version: "v1", Plural: "serviceaccounts", Kind: "ServiceAccount", Namespaced: true}
	obj := kubetest.Object{"apiVersion": "v1", "kind": "ServiceAccount", "metadata": kubetest.Object{"name": "a", "namespace": "t"}}
	o, err := c.ApplyObject(context.Background(), res, "t", "a", obj)
	uid := kube.Meta(o).String("uid")
	if err != nil || uid == "" {
		t.Fatalf("%v %v", o, err)
	}
	if err := c.DeleteUID(context.Background(), res, "t", "a", "not-the-uid"); !kube.IsConflict(err) {
		t.Fatalf("a wrong uid: %v", err)
	}
	if _, ok := s.Get("serviceaccounts", "t", "a"); !ok {
		t.Fatal("deleted with a wrong uid")
	}
	if err := c.DeleteUID(context.Background(), res, "t", "a", uid); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Get("serviceaccounts", "t", "a"); ok {
		t.Fatal("not deleted with the uid")
	}
}
