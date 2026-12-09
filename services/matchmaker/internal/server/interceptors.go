package server

import (
	"context"
	"log/slog"
	"runtime/debug"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	matchmakingv1 "github.com/Jeonhyeongbin/PvpMatchMakerPractice/gen/go/matchmaking/v1"
)

// requestIDKey는 API 게이트웨이가 붙여 보내는 요청 ID의 gRPC 메타데이터 키다.
const requestIDKey = "x-request-id"

// logUnary는 호출마다 메서드, 결과 코드, 걸린 시간, 요청 ID를 한 줄로 남긴다.
// 게이트웨이 로그와 같은 request_id가 찍히므로 한 요청을 두 서비스에서 이어 볼 수 있다.
// 클라이언트가 2~5초마다 보내는 GetTicket 폴링 성공은 Debug로 낮춰 로그가 폴링으로 덮이지 않게 한다.
func logUnary(log *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()
		res, err := handler(ctx, req)
		code := status.Code(err)

		level := slog.LevelInfo
		switch {
		case code == codes.Internal || code == codes.Unknown || code == codes.Unavailable || code == codes.DataLoss:
			level = slog.LevelWarn
		case code == codes.OK && info.FullMethod == matchmakingv1.MatchmakingService_GetTicket_FullMethodName:
			level = slog.LevelDebug
		}
		log.Log(ctx, level, "grpc call",
			"method", info.FullMethod,
			"code", code.String(),
			"duration_ms", float64(time.Since(start).Microseconds())/1000,
			"request_id", requestIDFrom(ctx),
		)
		return res, err
	}
}

// requestIDFrom은 들어온 gRPC 메타데이터에서 요청 ID를 꺼낸다. 게이트웨이를 거치지 않은 호출이면 빈 문자열.
func requestIDFrom(ctx context.Context) string {
	if v := metadata.ValueFromIncomingContext(ctx, requestIDKey); len(v) > 0 {
		return v[0]
	}
	return ""
}

// recoverUnary는 핸들러 패닉을 Internal 오류로 바꿔 서버 프로세스가 다운되지 않게 한다.
func recoverUnary(log *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (res any, err error) {
		defer func() {
			if r := recover(); r != nil {
				log.Error("grpc handler panicked", "method", info.FullMethod, "panic", r, "stack", string(debug.Stack()))
				err = status.Error(codes.Internal, "internal error")
			}
		}()
		return handler(ctx, req)
	}
}
