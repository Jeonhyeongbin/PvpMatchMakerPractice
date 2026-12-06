// matchmaker는 매칭 gRPC 서비스다. 티켓을 모아 Agones에 게임 서버를 할당받고, 접속 정보를 티켓에 기록한다.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"

	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/allocation"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/config"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/matchmaking"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/metrics"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/routing"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/server"
)

// 종료 신호를 받은 뒤 진행 중인 요청을 끝내도록 기다리는 최대 시간.
const shutdownTimeout = 10 * time.Second

func main() {
	defaultConfig := os.Getenv("MATCHMAKER_CONFIG")
	if defaultConfig == "" {
		defaultConfig = "config/matchmaker.yaml"
	}
	configPath := flag.String("config", defaultConfig, "path to the YAML config file (env MATCHMAKER_CONFIG)")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, *configPath, log); err != nil {
		log.Error("matchmaker exited", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, configPath string, log *slog.Logger) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}

	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	m := metrics.New(reg)

	allocator, err := newAllocator(cfg.Allocation, log)
	if err != nil {
		return err
	}
	router := newRouter(cfg.Routing)

	opts := cfg.MatchmakingOptions()
	store := matchmaking.NewStore()
	modes := matchmaking.NewGameModes(opts.GameModes)
	pool := matchmaking.NewMemoryPool()
	svc := matchmaking.NewService(store, modes, pool, matchmaking.SystemClock, m)
	engine := matchmaking.NewEngine(modes, pool, store, allocator, router, opts, matchmaking.SystemClock, m, log)

	grpcServer, health := server.NewGRPCServer(svc, log)
	grpcLis, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		return fmt.Errorf("listen grpc: %w", err)
	}
	httpServer := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           server.NewHTTPHandler(reg),
		ReadHeaderTimeout: 5 * time.Second,
	}

	errc := make(chan error, 2)
	go func() { errc <- grpcServer.Serve(grpcLis) }()
	go func() {
		if err := httpServer.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
	}()

	engineCtx, stopEngine := context.WithCancel(context.Background())
	engineDone := make(chan struct{})
	go func() {
		defer close(engineDone)
		engine.Run(engineCtx)
	}()

	log.Info("matchmaker started",
		"grpc_addr", cfg.GRPCAddr, "http_addr", cfg.HTTPAddr,
		"allocation", cfg.Allocation.Mode, "routing", cfg.Routing.Mode, "game_modes", len(opts.GameModes))

	var serveErr error
	select {
	case <-ctx.Done():
		log.Info("shutting down")
	case serveErr = <-errc:
		log.Error("server failed", "err", serveErr)
	}

	// 1) 헬스 체크를 NOT_SERVING으로 바꿔 새 요청이 다른 Pod로 가게 하고
	// 2) 매칭 루프를 멈춘 뒤 3) 진행 중인 요청을 마무리한다.
	health.Shutdown() // 모든 서비스를 NOT_SERVING으로 바꾼다.
	stopEngine()
	<-engineDone

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		grpcServer.GracefulStop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-shutdownCtx.Done():
		grpcServer.Stop()
	}
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Warn("http shutdown", "err", err)
	}
	return serveErr
}

func newAllocator(cfg config.AllocationConfig, log *slog.Logger) (allocation.Allocator, error) {
	switch cfg.Mode {
	case config.AllocatorAgones:
		client, err := allocation.NewKubernetesClient()
		if err != nil {
			return nil, err
		}
		return &allocation.Agones{Client: client, Namespace: cfg.Namespace, PortName: cfg.PortName, Log: log}, nil
	default:
		return &allocation.Fake{Address: cfg.Fake.Address, Port: cfg.Fake.Port, Capacity: cfg.Fake.Capacity, Log: log}, nil
	}
}

func newRouter(cfg config.RoutingConfig) routing.Router {
	if cfg.Mode == config.RoutingQuilkin {
		q := cfg.Quilkin
		return routing.Quilkin{
			PublicHost:      q.PublicHost,
			PublicPort:      q.PublicPort,
			TokenLength:     q.TokenLengthBytes,
			TokenAnnotation: q.TokenAnnotation,
		}
	}
	return routing.Direct{}
}
