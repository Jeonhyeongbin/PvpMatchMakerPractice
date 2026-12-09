package server

import (
	"log/slog"
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	matchmakingv1 "github.com/Jeonhyeongbin/PvpMatchMakerPractice/gen/go/matchmaking/v1"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/matchmaking"
)

// NewGRPCServer는 매칭 서비스, gRPC 헬스 체크, 리플렉션(grpcurl용)을 등록한 서버를 만든다.
// 돌려주는 health 서버로 종료 직전에 NOT_SERVING을 알릴 수 있다.
func NewGRPCServer(svc *matchmaking.Service, log *slog.Logger) (*grpc.Server, *health.Server) {
	// 바깥부터: 로그 → 패닉 복구 → 핸들러. 패닉도 Internal로 바뀐 뒤 로그에 남는다.
	s := grpc.NewServer(grpc.ChainUnaryInterceptor(logUnary(log), recoverUnary(log)))
	matchmakingv1.RegisterMatchmakingServiceServer(s, New(svc))

	hs := health.NewServer()
	hs.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	hs.SetServingStatus(matchmakingv1.MatchmakingService_ServiceDesc.ServiceName, healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(s, hs)

	reflection.Register(s)
	return s, hs
}

// NewHTTPHandler는 Kubernetes 프로브와 Prometheus 수집용 HTTP 핸들러다.
func NewHTTPHandler(gatherer prometheus.Gatherer) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("ok"))
	})
	mux.Handle("GET /metrics", promhttp.HandlerFor(gatherer, promhttp.HandlerOpts{}))
	return mux
}
