// Package gateway는 클라이언트와 게임 서버(UE)의 HTTP/JSON 요청을 매치메이커와 전적 서비스의 gRPC 호출로 바꾼다.
//
// 라우트(POST /v1/tickets 등)는 직접 짜지 않는다. proto의 google.api.http 주석으로 생성된
// *.pb.gw.go가 만들고, 이 패키지는 그 앞뒤에 요청 ID, 접근 로그, 시간 제한,
// 문서와 헬스 체크를 붙인다.
package gateway

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	// 매치메이커가 오류에 붙이는 상세(google.rpc.ErrorInfo, BadRequest)를 JSON으로 바꾸려면
	// 그 타입이 이 바이너리에 등록돼 있어야 한다. 빠지면 409·400이 "failed to marshal error message" 500이 된다.
	_ "google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"

	matchmakingv1 "github.com/Jeonhyeongbin/PvpMatchMakerPractice/gen/go/matchmaking/v1"
	recordv1 "github.com/Jeonhyeongbin/PvpMatchMakerPractice/gen/go/record/v1"
)

// Options는 게이트웨이 동작 설정이다.
type Options struct {
	// gRPC 호출 한 번을 기다리는 최대 시간. 넘으면 504 Gateway Timeout.
	RequestTimeout time.Duration
	Log            *slog.Logger
}

// New는 게이트웨이 전체 HTTP 핸들러를 만든다. matchmaker와 record는 각 서비스의 gRPC 연결이다.
//
//	/v1/...          매칭과 전적 API (생성 코드가 gRPC로 바꿔 호출)
//	/openapi.json    OpenAPI 문서
//	/docs            Swagger UI
//	/healthz         게이트웨이 프로세스가 살아 있는지
//	/readyz          매치메이커까지 연결되는지 (전적 서비스가 없어도 매칭은 되므로 보지 않는다)
func New(ctx context.Context, matchmaker, record *grpc.ClientConn, opts Options) (http.Handler, error) {
	if opts.RequestTimeout <= 0 {
		return nil, fmt.Errorf("gateway: RequestTimeout must be positive")
	}
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}

	// 1) 서비스 API: 생성된 grpc-gateway 라우트에 시간 제한을 씌운다.
	// gRPC 오류 코드는 기본 규칙으로 HTTP 상태가 된다
	// (ALREADY_EXISTS → 409, NOT_FOUND → 404, DEADLINE_EXCEEDED → 504 ...).
	api := runtime.NewServeMux(
		runtime.WithMetadata(forwardRequestID),
	)
	if err := matchmakingv1.RegisterMatchmakingServiceHandler(ctx, api, matchmaker); err != nil {
		return nil, fmt.Errorf("register matchmaking routes: %w", err)
	}
	if err := recordv1.RegisterRecordServiceHandler(ctx, api, record); err != nil {
		return nil, fmt.Errorf("register record routes: %w", err)
	}
	var apiHandler http.Handler = api
	apiHandler = withTimeout(apiHandler, opts.RequestTimeout)

	// 2) 경로별로 나누기.
	mux := http.NewServeMux()
	mux.Handle("/v1/", apiHandler)
	mux.HandleFunc("GET /openapi.json", serveSpec)
	mux.HandleFunc("GET /docs", serveDocs)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeText(w, http.StatusOK, "ok")
	})
	mux.HandleFunc("GET /readyz", readyz(healthpb.NewHealthClient(matchmaker)))

	// 3) 모든 요청에 공통으로 씌운다. 아래에 쓴 것일수록 바깥이라 먼저 실행된다.
	//    요청이 들어오면: withRequestID → withAccessLog → mux
	var h http.Handler = mux
	h = withAccessLog(h, opts.Log)
	h = withRequestID(h) // 접근 로그가 요청 ID를 읽으므로 그보다 바깥에 둔다
	return h, nil
}

// readyz는 매치메이커의 gRPC 헬스 체크까지 통과해야 200을 준다.
// Kubernetes readinessProbe로 쓰면 매치메이커가 없을 때 이 게이트웨이로 트래픽이 오지 않는다.
func readyz(hc healthpb.HealthClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		res, err := hc.Check(ctx, &healthpb.HealthCheckRequest{
			Service: matchmakingv1.MatchmakingService_ServiceDesc.ServiceName,
		})
		if err != nil || res.GetStatus() != healthpb.HealthCheckResponse_SERVING {
			writeText(w, http.StatusServiceUnavailable, "matchmaker not ready")
			return
		}
		writeText(w, http.StatusOK, "ok")
	}
}

func writeText(w http.ResponseWriter, code int, body string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(body))
}
