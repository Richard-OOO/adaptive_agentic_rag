package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Richard-OOO/adaptive_agentic_rag/gateway/internal/circuitbreaker"
	"github.com/Richard-OOO/adaptive_agentic_rag/gateway/internal/config"
	"github.com/Richard-OOO/adaptive_agentic_rag/gateway/internal/metrics"
	"github.com/Richard-OOO/adaptive_agentic_rag/gateway/internal/middleware"
	"github.com/Richard-OOO/adaptive_agentic_rag/gateway/internal/proxy"
	"github.com/Richard-OOO/adaptive_agentic_rag/gateway/internal/ratelimit"
)

func main() {
	healthcheck := flag.Bool("healthcheck", false, "probe local gateway /health and exit")
	flag.Parse()

	cfg, err := config.LoadFromEnv()
	if err != nil {
		slog.Error("failed to load gateway config", "error", err)
		os.Exit(1)
	}

	if *healthcheck {
		os.Exit(runHealthcheck(cfg.ListenAddr))
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	reg := metrics.NewRegistry()

	var lim ratelimit.Limiter
	if cfg.RedisAddr != "" {
		rl := ratelimit.NewRedisLimiter(cfg.RedisAddr, cfg.RedisPassword, cfg.RateLimitRPS, cfg.RateLimitBurst, reg.IncRateLimitFallback)
		defer rl.Close()
		lim = rl
		logger.Info("initialized distributed redis rate limiter", "redis_addr", cfg.RedisAddr)
	} else {
		lim = ratelimit.NewMemoryLimiter(cfg.RateLimitRPS, cfg.RateLimitBurst)
		logger.Info("initialized in-memory rate limiter", "rps", cfg.RateLimitRPS, "burst", cfg.RateLimitBurst)
	}

	breaker := circuitbreaker.New(cfg.CBFailureThreshold, cfg.CBOpenDuration)
	gwProxy := proxy.New(cfg.UpstreamURL, breaker, reg, cfg.UpstreamTimeout, cfg.InternalSecret)

	mux := http.NewServeMux()
	mux.HandleFunc("/health", gwProxy.HealthHandler(false))
	mux.HandleFunc("/ready", gwProxy.HealthHandler(true))
	mux.HandleFunc("/metrics", reg.Handler())
	mux.HandleFunc("/v1/chat/completions", gwProxy.OpenAIChatCompletions)
	mux.Handle("/", gwProxy)

	handler := chain(
		mux,
		middleware.RecoverAndLog(logger, reg),
		middleware.CORS(cfg.AllowedOrigins),
		middleware.MaxBodySize(cfg.MaxBodyBytes),
		middleware.Auth(cfg, reg),
		middleware.RateLimit(lim, reg),
	)

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.Info("starting adaptive-rag go gateway",
			"listen", cfg.ListenAddr,
			"upstream", cfg.UpstreamURL.String(),
			"auth_enabled", cfg.RequireAuth,
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		if err != nil {
			logger.Error("gateway server error", "error", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		logger.Info("shutting down gateway gracefully")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Error("graceful shutdown failed", "error", err)
			os.Exit(1)
		}
	}
}

func chain(h http.Handler, mws ...func(http.Handler) http.Handler) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

func runHealthcheck(listenAddr string) int {
	target := listenAddr
	if strings.HasPrefix(target, ":") {
		target = "127.0.0.1" + target
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + target + "/health")
	if err != nil {
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return 1
	}
	return 0
}
