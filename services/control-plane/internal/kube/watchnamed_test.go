package kube_test

import (
	"context"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/kubetest"
)

// A Role that names one ConfigMap with resourceNames allows a watch only when the request carries the name as a field selector.
func TestWatchNamedSendsTheNameAsAFieldSelector(t *testing.T) {
	s := kubetest.New()
	defer s.Close()
	cms := kube.Resource{Version: "v1", Plural: "configmaps", Namespaced: true}
	s.Seed("configmaps", kubetest.Object{"metadata": kubetest.Object{"name": "a2a-gate-access", "namespace": "gate"}})
	c := newClient(t, s)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st, err := c.WatchNamed(ctx, cms, "gate", "a2a-gate-access", "")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	found := false
	for _, r := range s.Requests() {
		if strings.Contains(r.Query, "watch=true") && strings.Contains(r.Query, "fieldSelector=metadata.name%3Da2a-gate-access") {
			found = true
		}
	}
	if !found {
		t.Fatalf("%v", s.Requests())
	}
	st2, err := c.Watch(ctx, cms, "gate", "")
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
}
