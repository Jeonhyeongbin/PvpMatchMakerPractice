package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"google.golang.org/grpc/metadata"
)

const (
	// RequestIDHeader는 요청 ID를 주고받는 HTTP 헤더다. 응답에도 같은 값을 돌려준다.
	RequestIDHeader = "X-Request-Id"
	// RequestIDMetadataKey는 매치메이커로 넘기는 gRPC 메타데이터 키다(소문자만 허용).
	RequestIDMetadataKey = "x-request-id"
)

// 클라이언트가 보낸 요청 ID는 로그에 그대로 찍히므로, 줄바꿈 같은 문자나 지나치게 긴 값은 받지 않는다.
var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// withRequestID는 요청마다 ID를 하나 정해 요청 헤더와 응답 헤더에 둔다.
// 클라이언트가 쓸 만한 값을 보냈으면 그대로 쓰고, 없거나 이상하면 새로 만든다.
// 같은 ID가 게이트웨이 로그, 매치메이커 로그, 클라이언트 응답에 모두 남아 한 요청을 따라갈 수 있다.
func withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get(RequestIDHeader)
		if !requestIDPattern.MatchString(id) {
			id = newRequestID()
		}
		r = r.Clone(r.Context()) // 받은 요청은 고치지 않고 복사본에 적는다
		r.Header.Set(RequestIDHeader, id)
		w.Header().Set(RequestIDHeader, id)
		next.ServeHTTP(w, r)
	})
}

// forwardRequestID는 grpc-gateway가 gRPC를 호출하기 직전에 불러, 요청 ID를 gRPC 메타데이터로 옮긴다.
// HTTP 헤더는 기본적으로 gRPC로 넘어가지 않으므로 이렇게 직접 넘겨야 한다.
func forwardRequestID(_ context.Context, r *http.Request) metadata.MD {
	return metadata.Pairs(RequestIDMetadataKey, r.Header.Get(RequestIDHeader))
}

func newRequestID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// withTimeout은 요청 ctx에 시간 제한을 건다. 생성 코드가 이 ctx로 gRPC를 호출하므로
// 매치메이커가 늦으면 DEADLINE_EXCEEDED가 되고, 게이트웨이는 504로 답한다.
func withTimeout(next http.Handler, d time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), d)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// statusRecorder는 핸들러가 보낸 HTTP 상태 코드를 기억해 접근 로그에 쓴다.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// Unwrap은 http.ResponseController가 원래 ResponseWriter의 기능(Flush 등)을 찾을 수 있게 한다.
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// withAccessLog는 요청마다 한 줄씩 남긴다.
// 클라이언트가 2~5초마다 보내는 티켓 조회(폴링) 성공은 Debug로 낮춰 로그가 폴링으로 덮이지 않게 한다.
func withAccessLog(next http.Handler, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)

		level := slog.LevelInfo
		switch {
		case rec.status >= 500:
			level = slog.LevelWarn
		case rec.status == http.StatusOK && r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/tickets/"):
			level = slog.LevelDebug
		case r.URL.Path == "/healthz" || r.URL.Path == "/readyz":
			level = slog.LevelDebug // 프로브는 몇 초마다 온다
		}
		log.Log(r.Context(), level, "http request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", float64(time.Since(start).Microseconds())/1000,
			"request_id", r.Header.Get(RequestIDHeader),
		)
	})
}
