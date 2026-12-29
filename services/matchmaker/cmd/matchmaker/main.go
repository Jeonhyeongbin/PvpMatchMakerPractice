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
	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/allocation"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/config"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/matchmaking"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/metrics"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/openmatch"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/routing"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/server"
)

// 종료 신호를 받은 뒤 진행 중인 요청을 끝내도록 기다리는 최대 시간.
const shutdownTimeout = 10 * time.Second

// 시작할 때 Redis에 연결되는지 확인하는 최대 시간.
const redisPingTimeout = 5 * time.Second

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

	rdb, err := newRedis(ctx, cfg.Redis)
	if err != nil {
		return err
	}
	// 매칭 루프와 gRPC 서버를 모두 멈춘 뒤(이 함수가 끝날 때) 닫는다.
	defer rdb.Close()

	// om-core 연결. NewClient는 연결을 미리 확인하지 않는다. om-core가 없으면 시작은 되지만
	// 티켓을 만들 때 오류가 난다. 매칭 루프와 gRPC 서버를 모두 멈춘 뒤 닫는다.
	omConn, err := grpc.NewClient(cfg.OpenMatch.Addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return fmt.Errorf("om-core client %s: %w", cfg.OpenMatch.Addr, err)
	}
	defer omConn.Close()

	opts := cfg.MatchmakingOptions()
	store := matchmaking.NewStore(rdb, opts.QueueTimeout, time.Duration(cfg.Matchmaking.TicketRetention))
	modes := matchmaking.NewGameModes(opts.GameModes)
	queue := openmatch.NewQueue(omConn, cfg.OpenMatch.MMFHost, cfg.OpenMatch.MMFPort)
	svc := matchmaking.NewService(store, queue, modes, opts.QueueTimeout, matchmaking.SystemClock, m, log)
	engine := matchmaking.NewEngine(modes, store, queue, allocator, router, opts, matchmaking.SystemClock, m, log)

	grpcServer, health := server.NewGRPCServer(svc, log)
	grpcLis, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		return fmt.Errorf("listen grpc: %w", err)
	}
	// om-core가 매칭할 때 부르는 MMF 서버. 매칭 루프가 om-core에 매치를 요청하면(Queue.Matches) om-core가 이 서버를 부른다.
	mmfServer := openmatch.NewMMFServer(openmatch.NewMMF(modes, matchmaking.FIFOMatch, matchmaking.SystemClock, m, log))
	mmfAddr := fmt.Sprintf(":%d", cfg.OpenMatch.MMFPort)
	mmfLis, err := net.Listen("tcp", mmfAddr)
	if err != nil {
		grpcLis.Close()
		return fmt.Errorf("listen mmf: %w", err)
	}
	httpServer := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           server.NewHTTPHandler(reg),
		ReadHeaderTimeout: 5 * time.Second,
	}

	errc := make(chan error, 3)
	go func() { errc <- grpcServer.Serve(grpcLis) }()
	go func() { errc <- mmfServer.Serve(mmfLis) }()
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
		"grpc_addr", cfg.GRPCAddr, "http_addr", cfg.HTTPAddr, "mmf_addr", mmfAddr, "redis_addr", cfg.Redis.Addr,
		"om_core_addr", cfg.OpenMatch.Addr,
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
	// MMF 서버는 매칭 루프가 부른 매칭 요청에 답하므로 매칭 루프보다 나중에 멈춘다.
	health.Shutdown() // 모든 서비스를 NOT_SERVING으로 바꾼다.
	stopEngine()
	<-engineDone

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	stopGRPC(shutdownCtx, grpcServer)
	stopGRPC(shutdownCtx, mmfServer)
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Warn("http shutdown", "err", err)
	}
	return serveErr
}

// stopGRPC는 진행 중인 호출이 끝나기를 기다렸다가 서버를 멈춘다. ctx가 먼저 끝나면 남은 호출을 끊는다.
func stopGRPC(ctx context.Context, s *grpc.Server) {
	stopped := make(chan struct{})
	go func() {
		s.GracefulStop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-ctx.Done():
		s.Stop()
	}
}

// newRedis는 Redis 클라이언트를 만들고 연결되는지 확인한다. 연결되지 않으면 시작하지 않는다.
func newRedis(ctx context.Context, cfg config.RedisConfig) (*redis.Client, error) {
	rdb := redis.NewClient(&redis.Options{
		Addr:     cfg.Addr,
		DB:       cfg.DB,
		Password: os.Getenv("REDIS_PASSWORD"),
	})
	pingCtx, cancel := context.WithTimeout(ctx, redisPingTimeout)
	defer cancel()
	if err := rdb.Ping(pingCtx).Err(); err != nil {
		rdb.Close()
		return nil, fmt.Errorf("connect redis %s: %w", cfg.Addr, err)
	}
	return rdb, nil
}

func newAllocator(cfg config.AllocationConfig, log *slog.Logger) (allocation.Allocator, error) {
	switch cfg.Mode {
	case config.AllocatorAgones:
		client, err := allocation.NewAgonesClient()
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
	return routing.Direct{PublicHost: cfg.Direct.PublicHost}
}
