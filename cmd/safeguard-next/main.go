// Command safeguard-next is the standalone backend for the next-generation
// long-horizon zero-approval security platform.
//
// Configuration (flags or environment variables):
//
//	-dsn / DATABASE_URL                  PostgreSQL DSN (required; only v2_ tables touched)
//	-addr / LISTEN_ADDR                  HTTP listen address (default 0.0.0.0:18787)
//	-runner / SAFEGUARD_RUNNER_URL        safeguard-runner URL (required for production)
//	-runner-token / SAFEGUARD_RUNNER_TOKEN runner bearer token
//	-data-dir / DATA_DIR                 local artifact directory (default ./data-next)
//	-workspace-root / WORKSPACE_ROOT     host path mounted to runner as workspace
//	-audit-root / AUDIT_ROOT             host path mounted to runner for audit logs
//	-skills-dir / SKILLS_DIR             host path to skills/ directory (optional)
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/telagod/safeguard/next/agents"
	"github.com/telagod/safeguard/next/auth"
	"github.com/telagod/safeguard/next/manager"
	"github.com/telagod/safeguard/next/models"
	"github.com/telagod/safeguard/next/netguard"
	"github.com/telagod/safeguard/next/server"
	"github.com/telagod/safeguard/next/settings"
	"github.com/telagod/safeguard/next/skillsvc"
	"github.com/telagod/safeguard/next/store"
	"github.com/telagod/safeguard/next/web"
)

func main() {
	var (
		dsn          = flag.String("dsn", envOr("DATABASE_URL", ""), "PostgreSQL DSN")
		addr         = flag.String("addr", envOr("LISTEN_ADDR", "0.0.0.0:18787"), "HTTP listen address")
		runnerURL    = flag.String("runner", envOr("SAFEGUARD_RUNNER_URL", ""), "safeguard-runner URL")
		runnerToken  = flag.String("runner-token", envOr("SAFEGUARD_RUNNER_TOKEN", ""), "runner bearer token")
		runIsolation = flag.String("run-isolation", envOr("SAFEGUARD_RUN_ISOLATION", "required"), "runner run_isolation (required)")
		dataDir      = flag.String("data-dir", envOr("DATA_DIR", "./data-next"), "data directory")
		wsRoot       = flag.String("workspace-root", envOr("WORKSPACE_ROOT", "/app/data-next/tasks"), "host workspace root mounted by runner")
		auRoot       = flag.String("audit-root", envOr("AUDIT_ROOT", "/app/data-next/egress-audit"), "host audit root mounted by runner")
		skillsDir    = flag.String("skills-dir", envOr("SKILLS_DIR", ""), "skills library directory (mounted into sandbox); default <data-dir>/skills-library")
		origins      = flag.String("allowed-origins", envOr("SAFEGUARD_NEXT_ALLOWED_ORIGINS", ""), "comma-separated CORS origins (empty = same-origin)")
		version      = flag.String("version", "next-dev", "reported version")
	)
	flag.Parse()

	if *dsn == "" {
		log.Fatal("DATABASE_URL (-dsn) is required")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := store.NewPool(ctx, *dsn)
	if err != nil {
		log.Fatalf("postgres connect: %v", err)
	}
	defer pool.Close()
	st := store.New(pool)
	if err := st.Migrate(ctx); err != nil {
		log.Fatalf("v2 table migration: %v", err)
	}
	log.Printf("[safeguard-next] v2_ tables migrated")

	box, err := models.NewSecretBox(*dataDir)
	if err != nil {
		log.Fatalf("secret box init: %v", err)
	}
	mm := models.NewManager(st, box)

	sms := settings.NewManager(st, box)
	guard := netguard.New()
	authSvc, err := auth.New(st, box, *dataDir)
	if err != nil {
		log.Fatalf("auth init: %v", err)
	}
	if err := authSvc.EnsureSetupToken(ctx); err != nil {
		log.Printf("setup token warning: %v", err)
	}

	builtinSkillsDir := envOr("SKILLS_BUILTIN_DIR", "/opt/next-skills-builtin")
	effectiveSkillsDir := *skillsDir
	if effectiveSkillsDir == "" {
		effectiveSkillsDir = filepath.Join(*dataDir, "skills-library")
	}
	skillLib := skillsvc.New(effectiveSkillsDir, builtinSkillsDir)
	if err := skillLib.Init(); err != nil {
		log.Printf("skills library init warning: %v", err)
	} else if items, lerr := skillLib.List(); lerr == nil {
		log.Printf("[safeguard-next] skills library ready: %d skills in %s", len(items), effectiveSkillsDir)
	}

	mgr, err := manager.New(manager.Config{
		DataDir:       filepath.Join(*dataDir, "artifacts"),
		WorkspaceRoot: *wsRoot,
		AuditRoot:     *auRoot,
		SkillsDir:     effectiveSkillsDir,
		RunnerURL:     *runnerURL,
		RunnerToken:   *runnerToken,
		RunIsolation:  *runIsolation,
		MaxConcurrent: 3,
		Settings:      sms,
		Guard:         guard,
	}, st, mm)
	if err != nil {
		log.Fatalf("manager init: %v", err)
	}
	// Push upstream proxy configuration to the platform egress proxy sandbox
	// immediately so all egress-proxy sandbox clients have pool config ready.
	_, _ = mgr.Egress().Push(ctx)
	if err := mgr.Recover(ctx); err != nil {
		log.Printf("recover interrupted runs warning: %v", err)
	}
	mgr.Start(ctx)
	defer mgr.Close()

	agentSvc := agents.NewService(agents.Config{DataDir: *dataDir}, st, mgr)
	if err := agentSvc.Start(ctx); err != nil {
		log.Fatalf("agents start: %v", err)
	}
	defer agentSvc.Close()
	agentFacade := agents.NewFacade(agentSvc)

	// Seed a default model from environment if no model is configured yet.
	if list, err := st.ListModels(ctx); err == nil && len(list) == 0 {
		baseURL := os.Getenv("OPENAI_BASE_URL")
		apiKey := os.Getenv("OPENAI_API_KEY")
		model := os.Getenv("LLM_MODEL")
		if baseURL != "" && apiKey != "" && model != "" {
			_, cerr := mm.Create(ctx, models.Input{
				Name: "env-default", Format: envOr("LLM_FORMAT", "openai"),
				BaseURL: baseURL, APIKey: apiKey, Model: model, IsDefault: true,
			})
			if cerr != nil {
				log.Printf("seed default model warning: %v", cerr)
			} else {
				log.Printf("[safeguard-next] seeded default model %s from environment", model)
			}
		}
	}

	var allowed []string
	for _, o := range splitComma(*origins) {
		allowed = append(allowed, o)
	}
	staticFS := web.FS()
	h := server.New(&server.Server{
		Skills: skillLib,
		Store:  st, Models: mm, Manager: mgr, Auth: authSvc, Guard: guard,
		AllowedOrigins: allowed, Version: *version, StaticFS: staticFS,
		Agents: agentSvc, Facade: agentFacade,
	})

	srv := &http.Server{
		Addr:              *addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	fmt.Printf("safeguard-next listening on %s\n", *addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("http serve: %v", err)
	}
}

func splitComma(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
