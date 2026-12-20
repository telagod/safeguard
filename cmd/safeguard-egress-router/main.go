package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/telagod/safeguard/sandbox"
)

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func serve(ctx context.Context, name, addr string, handler http.Handler) error {
	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 15 * time.Second,
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	log.Printf("[egress-router] %s listening on %s", name, addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func main() {
	secret := envOr(sandbox.EnvEgressRouterToken, envOr(sandbox.EnvRunnerToken, ""))
	if secret == "" {
		log.Fatalf("[egress-router] %s or %s is required", sandbox.EnvEgressRouterToken, sandbox.EnvRunnerToken)
	}
	publicConfig := envOr(sandbox.EnvEgressRouterPublicConfig, sandbox.DefaultEgressRouterPublicConfig)
	privateConfig := envOr(sandbox.EnvEgressRouterPrivateConfig, sandbox.DefaultEgressRouterPrivateConfig)
	publicAddr := envOr(sandbox.EnvEgressRouterAddr, sandbox.DefaultEgressRouterAddr)
	privateAddr := envOr(sandbox.EnvEgressRouterPrivateAddr, sandbox.DefaultEgressRouterPrivateAddr)
	healthFile := envOr(sandbox.EnvEgressRouterHealthFile, sandbox.DefaultEgressRouterHealthFile)

	publicStore := sandbox.NewUpstreamProxyStore(publicConfig)
	privateStore := sandbox.NewUpstreamProxyStore(privateConfig)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if healthFile != "" {
		go func() {
			ticker := time.NewTicker(5 * time.Second)
			defer ticker.Stop()
			var lastErr string
			write := func() {
				if err := sandbox.WriteEgressRouterHealth(healthFile, publicStore, privateStore); err != nil {
					if msg := err.Error(); msg != lastErr {
						log.Printf("[egress-router] health snapshot write failed: %v", err)
						lastErr = msg
					}
				} else {
					lastErr = ""
				}
			}
			write()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					write()
				}
			}
		}()
	}
	errCh := make(chan error, 2)
	go func() {
		errCh <- serve(ctx, "public", publicAddr, &sandbox.EgressRouterHandler{Store: publicStore, Secret: secret})
	}()
	if privateAddr != "" {
		go func() {
			errCh <- serve(ctx, "private", privateAddr, &sandbox.EgressRouterHandler{Store: privateStore, Secret: secret})
		}()
	}
	log.Printf("[egress-router] config public=%s private=%s", publicConfig, privateConfig)
	select {
	case <-ctx.Done():
	case err := <-errCh:
		if err != nil {
			log.Fatalf("[egress-router] failed: %v", err)
		}
	}
}
