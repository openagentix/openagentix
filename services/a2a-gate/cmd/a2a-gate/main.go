// Command a2a-gate is the OpenAgentix A2A gate: an authenticating reverse proxy in front of the kagent
// controller's A2A port. See package gate for what it does and ADR 0006 for why.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/openagentix/openagentix/services/a2a-gate/internal/access"
	"github.com/openagentix/openagentix/services/a2a-gate/internal/auth"
	"github.com/openagentix/openagentix/services/a2a-gate/internal/config"
	"github.com/openagentix/openagentix/services/a2a-gate/internal/gate"
	"github.com/openagentix/openagentix/services/a2a-gate/internal/rules"
)

// maxHeaderBytes is the largest request header block the server reads (the net/http default is 1 MiB).
const maxHeaderBytes = 16 << 10

// version is stamped at build time with -ldflags "-X main.version=...".
var version = "dev"

// deps are the parts a test replaces.
type deps struct {
	Stdout   io.Writer     // audit lines
	Log      *slog.Logger  // process log
	OnListen func(string)  // receives the bound address
	Reviewer auth.Reviewer // nil: the in-cluster TokenReview client
}

func main() {
	level := slog.LevelInfo
	if v := os.Getenv("A2A_GATE_LOG_LEVEL"); v != "" {
		_ = level.UnmarshalText([]byte(v))
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := run(ctx, os.Getenv, deps{Stdout: os.Stdout, Log: log}); err != nil && !errors.Is(err, context.Canceled) {
		log.Error("a2a-gate stopped", "err", err)
		os.Exit(1)
	}
	log.Info("a2a-gate stopped")
}

func run(ctx context.Context, getenv func(string) string, d deps) error {
	cfg, err := config.Load(getenv)
	if err != nil {
		return fmt.Errorf("invalid configuration: %w", err)
	}
	rl, err := rules.Load(cfg.RulesPath)
	if err != nil {
		return fmt.Errorf("invalid rules: %w", err)
	}
	rv := d.Reviewer
	if rv == nil {
		c, err := auth.InClusterTokenReview()
		if err != nil {
			return fmt.Errorf("token review: %w", err)
		}
		rv = c
	}
	uk, err := loadUserKey(cfg, d.Log)
	if err != nil {
		return err
	}
	// Grants of AgentAccess resources (ADR 0016): a directory the controller writes. Unset: nothing changes. The source starts with
	// the list it can read now (none, when the directory or the list is not usable) and checks the mount every A2A_GATE_ACCESS_POLL (2 s) and reads it when its version changed.
	var grants auth.Grants
	if cfg.AccessDir != "" {
		ac := access.Config{AgentsNamespace: cfg.AccessAgentsNamespace, CallerNamespaces: cfg.AccessCallerNamespaces, Grantees: cfg.AccessGrantees, AllowedMethods: cfg.AccessAllowedMethods, Chart: rl}
		if err := ac.Check(); err != nil {
			return fmt.Errorf("invalid access configuration: %w", err)
		}
		src := access.NewSource(cfg.AccessDir, ac, d.Log)
		src.Reload()
		go src.Run(ctx, cfg.AccessPoll)
		grants = src
		d.Log.Info("access list: resource grants are on", "grants", src.Len(), "agents_namespace", cfg.AccessAgentsNamespace)
	}
	h, err := gate.New(gate.Options{
		UpstreamURL: cfg.Upstream,
		Auth: auth.New(auth.Options{
			Rules: rl, Access: grants, Audience: cfg.Audience, Reviewer: rv,
			Keys: &auth.DirKeys{Dir: cfg.KeysDir, TTL: 10 * time.Second, OnProblem: func(name, why string) {
				d.Log.Warn("key hash file unusable: that caller cannot authenticate with a key", "caller", name, "why", why)
			}},
		}),
		Audit:       slog.New(slog.NewJSONHandler(d.Stdout, nil)),
		AuditUserID: cfg.AuditUserID, UserKey: uk, SniffBytes: cfg.SniffBytes, MaxBody: cfg.MaxBody, MaxInFlight: cfg.MaxInFlight,
		RoutesFile: cfg.RoutesFile, WorkloadNamespace: cfg.WorkloadNamespace, WorkloadPort: cfg.WorkloadPort,
		PublicURL: cfg.PublicURL, Ctx: ctx, Log: d.Log,
		WorkloadHeaderTimeout: time.Duration(cfg.WorkloadHeaderTimeoutSeconds) * time.Second, WorkloadMaxInFlight: cfg.WorkloadMaxInFlight,
	})
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	callers := make([]string, 0, len(rl.Callers))
	for _, c := range rl.Callers {
		callers = append(callers, c.Name)
	}
	d.Log.Info("a2a-gate starting", "version", version, "listen", ln.Addr().String(), "upstream", cfg.Upstream,
		"audience", cfg.Audience, "audit_user_id", cfg.AuditUserID, "audit_key_id", uk.ID(), "callers", callers,
		"container_agents", cfg.RoutesFile != "")
	if d.OnListen != nil {
		d.OnListen(ln.Addr().String())
	}
	// No write timeout: an A2A stream (SSE) can run for minutes. Slow headers are cut, and a header block above 16 KiB
	// is refused (431): the real callers send well under 4 KiB (a ServiceAccount token is about 1 KiB). The start of
	// a body has its own read deadline in the gate.
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: maxHeaderBytes}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		// ADR 0024 Amendment 2: the requests and streams in flight run on for up to the drain time (A2A_GATE_DRAIN_SECONDS)
		sctx, cancel := context.WithTimeout(context.Background(), cfg.DrainTimeout)
		defer cancel()
		if err := srv.Shutdown(sctx); err != nil {
			d.Log.Info("a2a-gate drain time is over, closing the open connections")
			_ = srv.Close()
		}
		return ctx.Err()
	}
}

// loadUserKey reads the key of the audit user id hash (ADR 0006, Amendment 2). A file that is there and unusable stops the
// gate: an operator who set it wants one key on every replica, and a short key is a mistake to fix, not to hide. A file that is
// not there (the Secret is optional in the chart) or no setting at all gives a random key for this process, with a warning
// and the key id "ephemeral" in every audit line, so a reader sees that those hashes cannot be joined with another pod's.
// Neither the key nor any part of it is logged: only the key id.
func loadUserKey(cfg config.Config, log *slog.Logger) (*gate.UserKey, error) {
	// The key also keys the conversation ids (ADR 0006, Amendment 3), so it is read, and may be required, in raw audit mode too.
	if cfg.AuditKeyFile != "" {
		k, err := gate.LoadUserKey(cfg.AuditKeyFile)
		switch {
		case err == nil:
			return k, nil
		case !errors.Is(err, fs.ErrNotExist):
			var pe *fs.PathError
			if errors.As(err, &pe) {
				err = pe.Err // the path, not the content; keep it short
			}
			return nil, fmt.Errorf("audit key file %s is unusable: %w", cfg.AuditKeyFile, err)
		}
	}
	if cfg.AuditKeyRequired {
		return nil, fmt.Errorf("no audit key file, and the key is required (A2A_GATE_AUDIT_KEY_REQUIRED=true: the chart sets it when the gate has more than one replica, because every replica must derive the same conversation ids). "+
			"Create the Secret %s in the namespace %s, then restart the gate: "+
			"kubectl create secret generic %s -n %s --from-file=key=<(openssl rand -hex 32). "+
			"A single replica can opt out with governance.a2a.audit.requireKey=false",
			cfg.AuditKeySecret, cfg.Namespace, cfg.AuditKeySecret, cfg.Namespace)
	}
	if cfg.AuditUserID == "raw" {
		log.Warn("no audit key file: conversation ids use a random key made for this process, so a conversation does not continue on another replica or after a restart",
			"A2A_GATE_AUDIT_KEY_FILE", cfg.AuditKeyFile)
		return gate.EphemeralUserKey(), nil
	}
	log.Warn("no audit key file: user id hashes and conversation ids use a random key made for this process, so the hashes differ between replicas and after a restart (user_key is \"ephemeral\" in the audit line) and a conversation does not continue on another replica or after a restart",
		"A2A_GATE_AUDIT_KEY_FILE", cfg.AuditKeyFile)
	return gate.EphemeralUserKey(), nil
}
