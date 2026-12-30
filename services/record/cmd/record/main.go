// record는 끝난 매치의 결과를 PostgreSQL에 저장하고 플레이어의 전적을 돌려주는 서비스다.
// 전적 조회는 gRPC(게이트웨이가 부름)로, 매치 결과는 HTTP(게임 서버가 부름)로 받는다.
//
//	go run ./services/record/cmd/record -db postgres://postgres@127.0.0.1:55432/postgres
package main

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	recordv1 "github.com/Jeonhyeongbin/PvpMatchMakerPractice/gen/go/record/v1"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/record/internal/record"
)

// 시작할 때 DB에 연결해 테이블을 준비하는 최대 시간.
const dbTimeout = 10 * time.Second

// 종료 신호를 받은 뒤 저장 중인 결과를 기다리는 최대 시간.
const shutdownTimeout = 10 * time.Second

func main() {
	addr := flag.String("addr", ":9091", "gRPC listen address")
	httpAddr := flag.String("http", ":8082", "HTTP listen address for match results from game servers")
	db := flag.String("db", cmp.Or(os.Getenv("RECORD_DB"), "postgres://postgres@127.0.0.1:55432/postgres"),
		"PostgreSQL connection string (env RECORD_DB)")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, *addr, *httpAddr, *db, log); err != nil {
		log.Error("record service exited", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, addr, httpAddr, dbURL string, log *slog.Logger) error {
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return fmt.Errorf("database pool: %w", err)
	}
	defer pool.Close()

	// DB에 연결되지 않으면 바로 종료한다. Kubernetes가 다시 띄우다가 DB가 준비되면 정상으로 돌아온다.
	dbCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	store, err := record.NewStore(dbCtx, pool)
	if err != nil {
		return err
	}

	server := record.NewServer(store, log)
	srv := grpc.NewServer()
	recordv1.RegisterRecordServiceServer(srv, server)
	healthpb.RegisterHealthServer(srv, health.NewServer())

	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	httpSrv := &http.Server{Addr: httpAddr, Handler: server.HTTPHandler(), ReadHeaderTimeout: 5 * time.Second}

	errc := make(chan error, 2)
	go func() { errc <- srv.Serve(lis) }()
	go func() { errc <- httpSrv.ListenAndServe() }()
	log.Info("record service started", "grpc", addr, "http", httpAddr)

	select {
	case <-ctx.Done():
		log.Info("shutting down")
		// ctx는 이미 끝났으므로 마무리 시간은 새 뿌리(Background)에서 잰다.
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		srv.GracefulStop()
		return httpSrv.Shutdown(shutdownCtx) // 저장 중인 결과를 마치고 멈춘다
	case err := <-errc:
		return fmt.Errorf("server: %w", err)
	}
}
