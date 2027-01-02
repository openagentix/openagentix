// Command console is the OpenAgentix console: a small JSON API over the AgentDefinition resources, and the web app
// (built with Svelte, embedded in this binary). See README.md and ADR 0007 ("Console").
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
	"syscall"
	"time"

	"github.com/openagentix/openagentix/services/console/ext"
	"github.com/openagentix/openagentix/services/console/internal/backend"
	"github.com/openagentix/openagentix/services/console/internal/builtin"
	"github.com/openagentix/openagentix/services/console/internal/config"
	"github.com/openagentix/openagentix/services/console/internal/fake"
	"github.com/openagentix/openagentix/services/console/internal/govern"
	"github.com/openagentix/openagentix/services/console/internal/knowledge"
	"github.com/openagentix/openagentix/services/console/internal/kube"
	"github.com/openagentix/openagentix/services/console/internal/observe"
	"github.com/openagentix/openagentix/services/console/internal/platform"
	"github.com/openagentix/openagentix/services/console/internal/playground"
	"github.com/openagentix/openagentix/services/console/internal/registry"
	"github.com/openagentix/openagentix/services/console/internal/server"
	"github.com/openagentix/openagentix/services/console/web"
)

// version is stamped at build time with -ldflags "-X main.version=...".
var version = "dev"

type deps struct {
	Stdout   io.Writer    // audit lines
	Log      *slog.Logger // process log
	OnListen func(string) // receives the bound address
}

func main() {
	level := slog.LevelInfo
	if v := os.Getenv("CONSOLE_LOG_LEVEL"); v != "" {
		_ = level.UnmarshalText([]byte(v))
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := run(ctx, os.Getenv, deps{Stdout: os.Stdout, Log: log}); err != nil && !errors.Is(err, context.Canceled) {
		log.Error("console stopped", "err", err)
		os.Exit(1)
	}
	log.Info("console stopped")
}

func run(ctx context.Context, getenv func(string) string, d deps) error {
	cfg, err := config.Load(getenv)
	if err != nil {
		return fmt.Errorf("invalid configuration: %w", err)
	}
	var (
		sch  govern.ScheduleSource
		reg  registry.Source
		acc  govern.AccessSource
		be   backend.Backend
		plat platform.Source
		auth ext.Authenticator
		ns   = cfg.Namespace
		// the key of the Playground user ids comes from the token file (builtin.TokenAuth.PlaygroundKey): the same token gives the same ids on every replica
		sessionKey func() []byte
		// agents that AgentAccess resources give the console's caller, read when the session is asked for (nil: none)
		grants func(context.Context) []string
	)
	if cfg.DevFake {
		plat = platform.Static{Value: fake.Platform()}
		be = fake.New(nil, cfg.DevFakeSettle)
		sch, acc = fake.Schedules{}, fake.Access{}
		reg = fake.Registry{}
		if cfg.TokenFile != "" {
			ta := &builtin.TokenAuth{Path: cfg.TokenFile}
			auth, sessionKey = ta, ta.PlaygroundKey
		} else {
			auth = builtin.StaticAuth{Token: config.DemoToken}
			d.Log.Warn("DEMO MODE: fake in-memory data, no cluster is read or written. Sign in with the token below.", "token", config.DemoToken)
		}
	} else {
		files := &platform.Files{CatalogPath: cfg.CatalogFile, PolicyPath: cfg.PolicyFile}
		b, err := files.Get()
		if err != nil {
			return fmt.Errorf("platform files: %w", err)
		}
		plat = files
		if ns == "" {
			ns = b.Catalog.Namespaces.Agents
		}
		if ns == "" {
			return errors.New("CONSOLE_NAMESPACE is not set and the catalog names no agents namespace")
		}
		ta := &builtin.TokenAuth{Path: cfg.TokenFile, MinLen: config.MinTokenLen, Reject: []string{config.DemoToken}}
		st, err := os.Stat(cfg.TokenFile)
		if err != nil || st.Size() == 0 {
			return fmt.Errorf("CONSOLE_TOKEN_FILE %s is missing or empty: the installer creates the console token Secret", cfg.TokenFile)
		}
		if tok, err := os.ReadFile(cfg.TokenFile); err != nil {
			return fmt.Errorf("CONSOLE_TOKEN_FILE %s cannot be read: %w", cfg.TokenFile, err)
		} else if why := builtin.WeakToken(string(tok), config.MinTokenLen, ta.Reject); why != "" {
			return fmt.Errorf("the console token in %s is too weak (%s). Anyone who can reach the port can try tokens, so the console will not start with it; generate a long random one, for example: openssl rand -hex 32", cfg.TokenFile, why)
		}
		auth, sessionKey = ta, ta.PlaygroundKey
		kc, err := kube.New(cfg.KubeAPI, cfg.KubeTokenFile, cfg.KubeCAFile)
		if err != nil {
			return err
		}
		kb := backend.NewKube(kc, ns, cfg.KagentAPI, plat)
		kb.Cap = cfg.ListMax
		be = kb
		// the registry page: always wired in the real mode; the served namespaces come from the policy file the controller reads, and a policy
		// without a registry block answers configured: false (ADR 0033 Amendment 13)
		reg = &registry.Kube{C: kc, Platform: plat, AgentsNamespace: ns}
		if cfg.SchedulesNamespace != "" {
			sch = govern.KubeSchedules{C: kc, Namespace: cfg.SchedulesNamespace}
		}
		if cfg.GateNamespace != "" {
			ka := govern.KubeAccess{C: kc, Namespace: cfg.GateNamespace}
			if cfg.AccessResources {
				ka.AgentsNamespace = ns // the AgentAccess resources of the agents namespace (ADR 0016)
			}
			acc = ka
		}
		if cfg.AccessResources && cfg.PlaygroundGrantCaller != "" {
			gc := &govern.GrantCache{Src: govern.KubeAccess{C: kc, AgentsNamespace: ns}, Caller: cfg.PlaygroundGrantCaller, TTL: 10 * time.Second}
			grants = gc.Agents
		}
	}
	var obs observe.Observability
	switch {
	case cfg.DevFake:
		obs = fake.Observe{}
	case cfg.MetricsURL != "" || cfg.TracesURL != "":
		comp := observe.Composite{}
		if cfg.MetricsURL != "" {
			comp.M = observe.NewProm(cfg.MetricsURL, &http.Client{Timeout: 8 * time.Second})
		}
		if cfg.TracesURL != "" {
			comp.T = observe.NewJaeger(cfg.TracesURL, &http.Client{Timeout: 8 * time.Second})
		}
		obs = comp
	}
	var play playground.Sender
	switch {
	case cfg.DevFake:
		play = &fake.Playground{}
	case cfg.A2AURL != "":
		play = &playground.Gate{URL: cfg.A2AURL, TokenFile: cfg.A2ATokenFile, Timeout: cfg.PlaygroundTimeout, Log: d.Log}
	}
	var know knowledge.Source
	switch {
	case cfg.DevFake:
		know = fake.Knowledge{}
	case cfg.KBURL != "":
		know = &knowledge.KB{URL: cfg.KBURL, TokenFile: cfg.KBTokenFile, Timeout: 8 * time.Second}
	}
	h := server.New(server.Options{
		Knowledge:  know,
		Playground: play, PlaygroundTimeout: cfg.PlaygroundTimeout, PlaygroundAgents: playAgents(cfg), PlaygroundGrants: grants,
		PlaygroundStream: cfg.PlaygroundStream, PlaygroundMaxTurns: cfg.PlaygroundMaxTurns,
		Observe: obs, Schedules: sch, Access: acc, Registry: reg,
		Backend: be, Platform: plat, Authenticator: auth, Authorizer: builtin.RoleAuthz{Viewer: cfg.Viewer},
		Audit:  builtin.LogAudit{Log: slog.New(slog.NewJSONHandler(d.Stdout, nil))},
		Static: web.FS(), Log: d.Log, Demo: cfg.DevFake, Namespace: ns, Context: cfg.Context, Version: version, RequestTimeout: cfg.RequestTimeout,
		SessionKey:   sessionKey,
		AllowedHosts: cfg.AllowedHosts, TrustedProxies: cfg.TrustedProxies, AuthFailLimit: cfg.AuthFailLimit, AuthFailLimitGlobal: cfg.AuthFailLimitGlobal, ValidatePerMinute: cfg.ValidatePerMinute, HSTS: cfg.HSTS,
	})
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	d.Log.Info("console starting", "version", version, "listen", ln.Addr().String(), "namespace", ns, "demo", cfg.DevFake, "viewer", cfg.Viewer)
	if d.OnListen != nil {
		d.OnListen(ln.Addr().String())
	}
	srv := server.HTTPServer(h)
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		// ADR 0024 Amendment 2: no new turn from now on (BeginDrain), the turns in flight run on for up to the drain time
		// (CONSOLE_DRAIN_SECONDS), then the ones still open end with server_shutdown (CutStreams) and the connections are closed.
		h.BeginDrain()
		done := make(chan struct{})
		go func() { _ = srv.Shutdown(context.Background()); close(done) }() // closes the listener at once, returns when no request is active
		timer := time.NewTimer(cfg.DrainTimeout)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
			d.Log.Info("console drain time is over, ending the open turns", "open_streams", h.OpenStreams())
			h.CutStreams()
			select {
			case <-done:
			case <-time.After(cutWait): // the events and the audit lines of the cut turns are written within milliseconds; this stays inside the 10 s of margin of the grace period
				_ = srv.Close()
			}
		}
		return ctx.Err()
	}
}

// cutWait is how long the console waits for the handlers of the cut turns (their last event and their audit line) before it closes the connections.
const cutWait = 7 * time.Second

// playAgents is the list the session carries: the configured one, or in demo mode the fake cluster's.
func playAgents(cfg config.Config) []string {
	if cfg.DevFake && cfg.PlaygroundAgents == nil {
		return fake.PlaygroundAgents
	}
	return cfg.PlaygroundAgents
}
