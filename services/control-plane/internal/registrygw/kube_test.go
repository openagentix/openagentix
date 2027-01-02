package registrygw_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/kubetest"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrygw"
)

// The controller must have no way to read or write a Secret through this package (ADR 0033 Amendment 7, point 6).

func TestTheGatewayKubeHasNoMethodThatCouldTouchASecret(t *testing.T) {
	typ := reflect.TypeOf((*registrygw.Kube)(nil)).Elem()
	var names []string
	for i := 0; i < typ.NumMethod(); i++ {
		names = append(names, typ.Method(i).Name)
	}
	want := map[string]bool{"Kinds": true, "List": true, "Watch": true, "GetGateway": true, "Lookup": true, "Apply": true, "DryRunApply": true, "DeleteIfUID": true}
	for _, n := range names {
		if !want[n] {
			t.Errorf("method %s is not one of the eight the gateway controller is allowed (every delete carries a uid precondition: there is no delete by name): a new one needs the ADR and a review", n)
		}
		if strings.Contains(strings.ToLower(n), "secret") {
			t.Errorf("method %s", n)
		}
	}
	if len(names) != len(want) {
		t.Errorf("methods %v", names)
	}
	// and none takes a resource: the kind is fixed by the list the adapter gave
	for i := 0; i < typ.NumMethod(); i++ {
		m := typ.Method(i)
		for j := 0; j < m.Type.NumIn(); j++ {
			if m.Type.In(j) == reflect.TypeOf(kube.Resource{}) {
				t.Errorf("method %s takes a kube.Resource: the caller could name Secrets", m.Name)
			}
		}
	}
}

type rec struct {
	calls     []string
	selectors []string
}

func (r *rec) ListAll(_ context.Context, res kube.Resource, _, sel string, _, _ int) ([]kube.Object, string, error) {
	r.calls = append(r.calls, "list "+res.Plural)
	r.selectors = append(r.selectors, sel)
	return nil, "1", nil
}
func (r *rec) WatchSelected(_ context.Context, res kube.Resource, _, sel, _ string) (*kube.Stream, error) {
	r.calls = append(r.calls, "watch "+res.Plural)
	r.selectors = append(r.selectors, sel)
	return nil, errors.New("x")
}
func (r *rec) Get(_ context.Context, res kube.Resource, _, _ string) (kube.Object, error) {
	r.calls = append(r.calls, "get "+res.Plural)
	return nil, nil
}
func (r *rec) ApplyObject(_ context.Context, res kube.Resource, _, _ string, _ kube.Object) (kube.Object, error) {
	r.calls = append(r.calls, "apply "+res.Plural)
	return kube.Object{"metadata": map[string]any{"uid": "u"}}, nil
}
func (r *rec) ApplyDryRun(_ context.Context, res kube.Resource, _, _ string, _ kube.Object) error {
	r.calls = append(r.calls, "dryrun "+res.Plural)
	return nil
}
func (r *rec) ListNamed(_ context.Context, res kube.Resource, _, _ string) ([]kube.Object, error) {
	r.calls = append(r.calls, "named "+res.Plural)
	return nil, nil
}
func (r *rec) DeleteUID(_ context.Context, res kube.Resource, _, _, _ string) error {
	r.calls = append(r.calls, "deleteuid "+res.Plural)
	return nil
}

func TestNewKubeRefusesSecretsAndClusterKinds(t *testing.T) {
	gw := kube.Resource{Group: "g", Version: "v1", Plural: "gws", Kind: "Gw", Namespaced: true}
	for name, rs := range map[string][]kube.Resource{
		"a Secret":          {gw, {Version: "v1", Plural: "secrets", Kind: "Secret", Namespaced: true}},
		"a cluster kind":    {gw, {Group: "rbac.authorization.k8s.io", Version: "v1", Plural: "clusterroles", Kind: "ClusterRole"}},
		"secrets, any case": {gw, {Version: "v1", Plural: "Secrets", Kind: "x", Namespaced: true}},
	} {
		if _, err := registrygw.NewKube(&rec{}, "tools", rs, "a=b"); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
	if _, err := registrygw.NewKube(&rec{}, "tools", []kube.Resource{gw}, "a=b"); err != nil {
		t.Fatalf("the control: %v", err)
	}
}

func TestApplyRefusesWhatTheAdapterDidNotListAndOtherNamespaces(t *testing.T) {
	gw := kube.Resource{Group: "g", Version: "v1", Plural: "gws", Kind: "Gw", Namespaced: true}
	r := &rec{}
	k, _ := registrygw.NewKube(r, "tools", []kube.Resource{gw}, "a=b")
	obj := kube.Object{"metadata": map[string]any{"name": "x"}}
	for name, m := range map[string]kube.Manifest{
		"a Secret":     {Resource: kube.Resource{Version: "v1", Plural: "secrets", Kind: "Secret", Namespaced: true}, Object: obj, Namespace: "tools"},
		"another kind": {Resource: kube.Resource{Group: "g", Version: "v1", Plural: "others", Kind: "O", Namespaced: true}, Object: obj, Namespace: "tools"},
		"another ns":   {Resource: gw, Object: obj, Namespace: "team"},
	} {
		if _, err := k.Apply(context.Background(), m); !errors.Is(err, registrygw.ErrNotAllowed) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(r.calls) != 0 {
		t.Fatalf("a refused object reached the client: %v", r.calls)
	}
	if _, err := k.Apply(context.Background(), kube.Manifest{Resource: gw, Object: obj, Namespace: "tools"}); err != nil || len(r.calls) != 1 {
		t.Fatalf("control: %v %v", err, r.calls)
	}
}

// The list and the watch of every kind use the one label selector: the controller sees its own objects and no others.
func TestListAndWatchOfEveryKindUseTheSameSelector(t *testing.T) {
	a := kube.Resource{Group: "g", Version: "v1", Plural: "gws", Kind: "Gw", Namespaced: true}
	b := kube.Resource{Group: "g", Version: "v1", Plural: "kids", Kind: "Kid", Namespaced: true}
	r := &rec{}
	k, err := registrygw.NewKube(r, "tools", []kube.Resource{a, b}, "owner=me")
	if err != nil || k.Kinds() != 2 {
		t.Fatalf("%v %d", err, k.Kinds())
	}
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		_, _, _ = k.List(ctx, i)
		_, _ = k.Watch(ctx, i, "1")
	}
	if _, _, err := k.List(ctx, 2); err == nil {
		t.Error("a kind that is not listed is refused")
	}
	if len(r.selectors) != 4 {
		t.Fatalf("%v", r.calls)
	}
	for i, s := range r.selectors {
		if s != "owner=me" {
			t.Errorf("call %d (%s) had the selector %q", i, r.calls[i], s)
		}
	}
}

// Lookup and DeleteIfUID are held to the same list of kinds and the same namespace as Apply: a Secret can be neither read nor removed through them.
func TestLookupAndDeleteIfUIDRefuseWhatTheAdapterDidNotList(t *testing.T) {
	gw := kube.Resource{Group: "g", Version: "v1", Plural: "gws", Kind: "Gw", Namespaced: true}
	r := &rec{}
	k, _ := registrygw.NewKube(r, "tools", []kube.Resource{gw}, "a=b")
	obj := kube.Object{"metadata": map[string]any{"name": "x"}}
	for name, m := range map[string]kube.Manifest{
		"a Secret":     {Resource: kube.Resource{Version: "v1", Plural: "secrets", Kind: "Secret", Namespaced: true}, Object: obj, Namespace: "tools"},
		"another kind": {Resource: kube.Resource{Group: "g", Version: "v1", Plural: "others", Kind: "O", Namespaced: true}, Object: obj, Namespace: "tools"},
		"another ns":   {Resource: gw, Object: obj, Namespace: "team"},
	} {
		if _, err := k.Lookup(context.Background(), m); !errors.Is(err, registrygw.ErrNotAllowed) {
			t.Errorf("lookup of %s: %v", name, err)
		}
		if err := k.DeleteIfUID(context.Background(), m, "u"); !errors.Is(err, registrygw.ErrNotAllowed) {
			t.Errorf("delete of %s: %v", name, err)
		}
	}
	if err := k.DeleteIfUID(context.Background(), kube.Manifest{Resource: gw, Object: obj, Namespace: "tools"}, ""); !errors.Is(err, registrygw.ErrNotAllowed) {
		t.Errorf("a delete without a uid: %v", err)
	}
	if len(r.calls) != 0 {
		t.Fatalf("a refused object reached the client: %v", r.calls)
	}
	if o, err := k.Lookup(context.Background(), kube.Manifest{Resource: gw, Object: obj, Namespace: "tools"}); err != nil || o != nil || len(r.calls) != 1 {
		t.Fatalf("control: %v %v %v", o, err, r.calls)
	}
}

// The rollback deletes by uid: the request carries the uid as a precondition, so an object that somebody else made at the same name (another uid) is not deleted.
func TestDeleteIfUIDSendsTheUidPreconditionAndLeavesAnObjectWithAnotherUid(t *testing.T) {
	srv := kubetest.New()
	defer srv.Close()
	cl := kube.New(srv.URL, srv.Client(), func() (string, error) { return "t", nil })
	res := kube.Resource{Version: "v1", Plural: "serviceaccounts", Kind: "ServiceAccount", Namespaced: true}
	k, err := registrygw.NewKube(cl, "tools", []kube.Resource{res}, "a=b")
	if err != nil {
		t.Fatal(err)
	}
	m := kube.Manifest{Resource: res, Namespace: "tools", Object: kube.Object{"metadata": map[string]any{"name": "x"}}}
	made := srv.Seed("serviceaccounts", kube.Object{"metadata": map[string]any{"namespace": "tools", "name": "x"}})
	uid := kube.Meta(made).String("uid")
	if uid == "" {
		t.Fatal("the fake gave no uid")
	}
	if err := k.DeleteIfUID(context.Background(), m, "another-uid"); !kube.IsConflict(err) {
		t.Fatalf("a delete with another uid: %v", err)
	}
	if _, ok := srv.Get("serviceaccounts", "tools", "x"); !ok {
		t.Fatal("an object with another uid was deleted")
	}
	if err := k.DeleteIfUID(context.Background(), m, uid); err != nil {
		t.Fatal(err)
	}
	if _, ok := srv.Get("serviceaccounts", "tools", "x"); ok {
		t.Fatal("the object with the uid was not deleted")
	}
	for _, r := range srv.Requests() {
		if r.Method == "DELETE" && !strings.Contains(string(r.Body), `"uid"`) {
			t.Errorf("a delete without the uid precondition: %s", r.Body)
		}
	}
}

// The delete of the gateway kube goes to the client's delete with a uid precondition, and to no other delete: a delete by name could remove an object that
// someone else made at the same name.
func TestDeleteIfUIDCallsTheClientDeleteWithTheUid(t *testing.T) {
	gw := kube.Resource{Group: "g", Version: "v1", Plural: "gws", Kind: "Gw", Namespaced: true}
	r := &rec{}
	k, _ := registrygw.NewKube(r, "tools", []kube.Resource{gw}, "a=b")
	if err := k.DeleteIfUID(context.Background(), kube.Manifest{Resource: gw, Object: kube.Object{"metadata": map[string]any{"name": "x"}}, Namespace: "tools"}, "u-1"); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 1 || r.calls[0] != "deleteuid gws" {
		t.Fatalf("calls: %v", r.calls)
	}
}
