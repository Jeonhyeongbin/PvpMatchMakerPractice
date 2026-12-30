// gateway는 HTTP/JSON 요청을 받아 매치메이커와 전적 서비스의 gRPC로 넘기는 API 게이트웨이다.
//
//	go run ./gateway/cmd/gateway -matchmaker 127.0.0.1:9090 -record 127.0.0.1:9091
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/gateway/internal/gateway"
)

const shutdownTimeout = 10 * time.Second

type config struct {
	addr           string
	matchmaker     string
	record         string
	requestTimeout time.Duration
}

func main() {
	var cfg config
	flag.StringVar(&cfg.addr, "addr", envOr("GATEWAY_ADDR", ":8080"), "HTTP listen address (env GATEWAY_ADDR)")
	flag.StringVar(&cfg.matchmaker, "matchmaker", envOr("MATCHMAKER_ADDR", "127.0.0.1:9090"), "matchmaker gRPC address (env MATCHMAKER_ADDR)")
	flag.StringVar(&cfg.record, "record", envOr("RECORD_ADDR", "127.0.0.1:9091"), "record service gRPC address (env RECORD_ADDR)")
	flag.DurationVar(&cfg.requestTimeout, "request-timeout", 5*time.Second, "max time to wait for one gRPC call")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, cfg, log); err != nil {
		log.Error("gateway exited", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, cfg config, log *slog.Logger) error {
	// 두 서비스는 같은 클러스터 안에만 있고 외부에 노출하지 않으므로 평문 gRPC로 부른다.
	// 클러스터 안의 다른 Pod까지 막아야 하면 NetworkPolicy나 서비스 메시의 mTLS를 붙인다.
	// grpc.NewClient는 바로 연결하지 않고, 첫 호출 때 연결한다. 서비스가 늦게 떠도 게이트웨이는 먼저 뜰 수 있다.
	plaintext := grpc.WithTransportCredentials(insecure.NewCredentials())
	matchmaker, err := grpc.NewClient(cfg.matchmaker, plaintext)
	if err != nil {
		return fmt.Errorf("matchmaker client: %w", err)
	}
	defer matchmaker.Close()
	record, err := grpc.NewClient(cfg.record, plaintext)
	if err != nil {
		return fmt.Errorf("record client: %w", err)
	}
	defer record.Close()

	handler, err := gateway.New(ctx, matchmaker, record, gateway.Options{RequestTimeout: cfg.requestTimeout, Log: log})
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              cfg.addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}

	errc := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
	}()
	log.Info("gateway started", "addr", cfg.addr, "matchmaker", cfg.matchmaker, "record", cfg.record, "request_timeout", cfg.requestTimeout.String())

	select {
	case <-ctx.Done():
		log.Info("shutting down")
	case err := <-errc:
		return fmt.Errorf("http server: %w", err)
	}

	// ctx는 이미 끝났으므로 마무리 시간은 새 뿌리(Background)에서 잰다.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
