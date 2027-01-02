// Command control-plane is the OpenAgentix control plane: a controller that turns an AgentDefinition into a running
// agent, its gateway key and its registration, within the platform catalog and policy. See docs/decisions/0007 and the
// README of this service.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/access"
	"github.com/openagentix/openagentix/services/control-plane/internal/adapters/agentgateway"
	"github.com/openagentix/openagentix/services/control-plane/internal/adapters/container"
	"github.com/openagentix/openagentix/services/control-plane/internal/adapters/kagent"
	"github.com/openagentix/openagentix/services/control-plane/internal/adapters/toolhive"
	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/catalog"
	"github.com/openagentix/openagentix/services/control-plane/internal/config"
	"github.com/openagentix/openagentix/services/control-plane/internal/core"
	"github.com/openagentix/openagentix/services/control-plane/internal/keys"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/registryctl"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrygw"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrylink"
	"github.com/openagentix/openagentix/services/control-plane/internal/routes"
)

// version is stamped at build time with -ldflags "-X main.version=...".
var version = "dev"

// deps are the parts a test replaces.
type deps struct {
	Log      *slog.Logger
	Kube     *kube.Client           // nil: the in-cluster client
	OnListen func(string)           // receives the bound health address
	Mint     func() (string, error) // nil: keys.Mint
}

func main() {
	level := slog.LevelInfo
	if v := os.Getenv("CONTROL_PLANE_LOG_LEVEL"); v != "" {
		_ = level.UnmarshalText([]byte(v))
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := run(ctx, os.Getenv, deps{Log: log}); err != nil && !errors.Is(err, context.Canceled) {
		log.Error("control-plane stopped", "err", err)
		os.Exit(1)
	}
	log.Info("control-plane stopped")
}

func run(ctx context.Context, getenv func(string) string, d deps) error {
	cfg, err := config.Load(getenv)
	if err != nil {
		return fmt.Errorf("invalid configuration: %w", err)
	}
	cat, err := catalog.LoadCatalog(cfg.CatalogFile)
	if err != nil {
		return fmt.Errorf("catalog: %w", err)
	}
	pol, err := catalog.LoadPolicy(cfg.PolicyFile)
	if err != nil {
		return fmt.Errorf("policy: %w", err)
	}
	if err := catalog.CheckPolicy(cat, pol); err != nil {
		return fmt.Errorf("policy: %w", err)
	}
	for _, a := range []struct{ kind, got, want string }{
		{"runtime", cat.Adapters.Runtime, "kagent"},
		{"modelGateway", cat.Adapters.ModelGateway, "agentgateway"},
		{"tools", cat.Adapters.Tools, "toolhive"},
	} {
		if a.got != a.want {
			return fmt.Errorf("catalog names the %s adapter %q; this build has only %q", a.kind, a.got, a.want)
		}
	}
	if a := cat.Adapters.Runtimes[api.RuntimeContainer]; a != "" && a != "container" {
		return fmt.Errorf("catalog names the runtime adapter %q for container agents; this build has only %q", a, "container")
	}
	cl := d.Kube
	if cl == nil {
		if cl, err = kube.InCluster(); err != nil {
			return err
		}
	}
	runtimes := map[string]core.Runtime{api.RuntimeBuiltin: kagent.New(cat, cl)}
	var routeList core.Routes // nil: no container runtime, no route list
	if cat.RuntimeAvailable(api.RuntimeContainer) {
		runtimes[api.RuntimeContainer] = container.New(cat, cl)
		routeList = &routes.Store{Kube: cl, Namespace: cat.Runtime.Container.GateNamespace, Name: routes.DefaultName}
	}

	// AgentAccess (ADR 0016): only when the policy has an access block, which the chart renders only for controlPlane.agentAccess.enabled.
	var accessCtrl *access.Controller
	if pol.Access != nil {
		accessCtrl = access.New(access.Config{Kube: cl, Policy: pol.Access, AgentsNamespace: cat.Namespaces.Agents, Log: d.Log})
	}

	// The governed registry (ADR 0033): only when the policy has a registry block, which the chart renders only for controlPlane.registry.enabled. With
	// it absent no registry watch is started. The policy was checked when it was loaded; New checks it again, so a bad deny list entry never gets here.
	// The tool gateways of the registry (ADR 0033 Amendment 7): only when the registry is on and the catalog has the gateway settings, which the chart renders
	// only for the same value. The gateway controller reads the registry controller and never a Secret.
	var regCtrl *registryctl.Controller
	var seedHashes, seedOrigins []string // the chart-seeded versions in force (ADR 0033 Amendment 11, point 12a): nil (no registry section) serves no chart- version and retires none; a list, even an empty one, retires what it leaves out
	seedHashes, seedOrigins = seedLists(cat.Registry)
	var gwCtrl *registrygw.Reconciler
	if pol.Registry != nil {
		gateways := cat.Tools.Toolhive != nil && cat.Tools.Toolhive.RegistryGateways != nil
		if regCtrl, err = registryctl.New(registryctl.Config{Kube: cl, Policy: pol.Registry, Log: d.Log, StatusRate: 50, Backoff: cfg.Backoff, GatewayGate: gateways, Seeds: seedHashes, SeedOrigins: seedOrigins}); err != nil {
			return fmt.Errorf("policy: %w", err)
		}
		if gateways {
			adapter := toolhive.New(cat)
			link, _ := runtimes[api.RuntimeBuiltin].(registrygw.LinkAdapter)
			var extra []registrygw.NamespacedKind
			if link != nil {
				extra = append(extra, registrygw.NamespacedKind{Resource: link.LinkResource(), Namespace: cat.Namespaces.Agents})
			}
			gk, err := registrygw.NewKube(cl, cat.Namespaces.Tools, adapter.GatewayResources(), adapter.GatewaySelector(), extra...)
			if err != nil {
				return fmt.Errorf("registry gateways: %w", err)
			}
			gwCtrl = registrygw.New(registrygw.Config{Reg: regCtrl, Tools: adapter, Kube: gk, Log: d.Log, Backoff: cfg.Backoff, StartSpread: cfg.Backoff, AllowedOrigins: pol.Registry.AllowedRemoteOrigins,
				Link: link, AgentsNamespace: cat.Namespaces.Agents,
				Caps: registrygw.Caps{PerNamespace: pol.Registry.Gateways.PerNamespace(), Total: pol.Registry.Gateways.Total()}})
		}
	}

	// The agents' side of the registry (ADR 0033 Amendment 10): only when the gateway controller runs, because an agent gets its tools from a gateway.
	var registryLinker core.RegistryLinker
	var statusGap time.Duration
	if gwCtrl != nil {
		l := registrylink.New(registrylink.Config{Reg: regCtrl, Gateways: gwCtrl, Platform: pol.Registry.PlatformNamespace, Served: pol.Registry.Namespaces, Allow: pol.AllowedProfiles})
		gwCtrl.OnGatewayChange(l.Touch)
		registryLinker = l
		statusGap = time.Second / time.Duration(pol.Registry.StatusRate())
	}
	ctrl := core.New(core.Config{
		Namespace: cat.Namespaces.Agents, Catalog: cat, Policy: pol,
		Kube: cl, Secrets: &keys.KubeSecrets{C: cl},
		Runtime: runtimes[api.RuntimeBuiltin], Runtimes: runtimes, Routes: routeList, Gateway: agentgateway.New(cl, cat.Namespaces.Gateway), Tools: toolhive.NewWithReader(cat, cl),
		Registry: registryLinker, StatusGap: statusGap,
		Log: d.Log, Mint: d.Mint, Resync: cfg.Resync, Backoff: cfg.Backoff, MinInterval: cfg.MinInterval, MinRecreateInterval: cfg.MinRecreateInterval,
	})

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !ctrl.Ready() || (accessCtrl != nil && !accessCtrl.Ready()) || (regCtrl != nil && !regCtrl.Ready()) || (gwCtrl != nil && !gwCtrl.Ready()) {
			http.Error(w, "first pass not finished", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, "ok\n")
		// A team namespace whose registry caches cannot be read does not make the controller unready (the platform namespace gate is the only one), but
		// it is said here, so an operator sees it without reading logs: one line per namespace, naming the kinds.
		if regCtrl != nil {
			for _, s := range regCtrl.NotInSync() {
				if s.PhaseNotRead {
					_, _ = io.WriteString(w, "registry: namespace "+s.Namespace+" phase not read (the Namespace object cannot be read: check the cluster role that grants get on it)\n")
					continue
				}
				_, _ = io.WriteString(w, "registry: namespace "+s.Namespace+" is not in sync ("+strings.Join(s.Kinds, ", ")+")\n")
			}
		}
	})
	ln, err := net.Listen("tcp", cfg.HealthAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.HealthAddr, err)
	}
	if d.OnListen != nil {
		d.OnListen(ln.Addr().String())
	}
	hs := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = hs.Serve(ln) }()
	d.Log.Info("control-plane started", "version", version, "namespace", cat.Namespaces.Agents, "health", ln.Addr().String(),
		"runtime", cat.Adapters.Runtime, "modelGateway", cat.Adapters.ModelGateway, "tools", cat.Adapters.Tools)

	actx, stopAccess := context.WithCancel(ctx)
	defer stopAccess()
	if accessCtrl != nil {
		d.Log.Info("agent access is on", "gateNamespace", pol.Access.GateNamespace, "callerNamespaces", pol.Access.CallerNamespaces, "maxGrants", pol.Access.MaxGrants)
		go func() { _ = accessCtrl.Run(actx) }()
	}
	if regCtrl != nil {
		d.Log.Info("the registry is on", "platformNamespace", pol.Registry.PlatformNamespace, "namespaces", pol.Registry.Namespaces, "defaultMode", pol.Registry.Approval.DefaultMode,
			"deniedDigests", len(pol.Registry.Blocked.Digests), "deniedOrigins", len(pol.Registry.Blocked.Origins), "allowedRemoteOrigins", len(pol.Registry.AllowedRemoteOrigins), "seededHashes", len(seedHashes))
		go func() { _ = regCtrl.Run(actx) }()
	}
	if gwCtrl != nil {
		d.Log.Info("the registry tool gateways are on", "toolsNamespace", cat.Namespaces.Tools, "maxGatewaysPerNamespace", pol.Registry.Gateways.PerNamespace(), "maxGateways", pol.Registry.Gateways.Total())
		go func() { _ = gwCtrl.Run(actx) }()
	}
	err = ctrl.Run(ctx)
	stopAccess()
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = hs.Shutdown(sctx)
	return err
}

// seedLists turns the catalog's registry section into the lists for the registry controller (ADR 0033 Amendment 11, point 12a). No section: nil lists (no
// chart- version is served, none is retired). A section always gives a list, also when its key is missing or null (the chart always renders the key with the
// registry on): an empty list retires the chart- versions, so a broken catalog fails toward stopping, never toward serving.
func seedLists(r *catalog.CatalogRegistry) (hashes, origins []string) {
	if r == nil {
		return nil, nil
	}
	hashes, origins = r.SeedHashes, r.SeedOrigins
	if hashes == nil {
		hashes = []string{}
	}
	return hashes, origins
}
