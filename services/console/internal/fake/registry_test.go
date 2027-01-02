package fake_test

import (
	"context"
	"testing"

	"github.com/openagentix/openagentix/services/console/internal/backend"
	"github.com/openagentix/openagentix/services/console/internal/fake"
	"github.com/openagentix/openagentix/services/console/internal/registry"
)

func TestDemoRegistryPagesAndRefusesANamespaceItDoesNotServe(t *testing.T) {
	var src registry.Source = fake.Registry{}
	ctx := context.Background()
	l, err := src.Versions(ctx, registry.Servers, "security-tools", "vulndb", registry.Page{Limit: 3})
	if err != nil || len(l.Items) != 3 || l.Continue == "" {
		t.Fatalf("%+v %v", l, err)
	}
	l2, _ := src.Versions(ctx, registry.Servers, "security-tools", "vulndb", registry.Page{Limit: 3, Continue: l.Continue})
	if len(l2.Items) != 1 || l2.Continue != "" {
		t.Fatalf("%+v", l2)
	}
	_, err = src.Items(ctx, registry.Servers, "kube-system", registry.Page{Limit: 5})
	if be, ok := err.(*backend.Error); !ok || be.Code != "namespace_not_served" {
		t.Fatalf("%v", err)
	}
	// a version the demo gives no status is unknown, and every history row names this version's own approval
	d, err := src.Version(ctx, registry.Servers, "security-tools", "vulndb", "1.6.0")
	if err != nil || d.State != "unknown" || len(d.History) != 0 {
		t.Fatalf("%+v %v", d, err)
	}
	d, _ = src.Version(ctx, registry.Servers, "security-tools", "vulndb", "1.3.0")
	if d.State != "Retired" || len(d.History) != 2 || d.History[0].Created >= d.History[1].Created {
		t.Fatalf("%+v", d.History)
	}
}
