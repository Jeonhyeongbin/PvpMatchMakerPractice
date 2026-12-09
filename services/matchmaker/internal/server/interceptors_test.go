package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	matchmakingv1 "github.com/Jeonhyeongbin/PvpMatchMakerPractice/gen/go/matchmaking/v1"
)

// callLogged는 logUnary로 핸들러 하나를 감싸 부르고, 남은 로그 줄(JSON)을 돌려준다.
func callLogged(t *testing.T, ctx context.Context, method string, handlerErr error) []map[string]any {
	t.Helper()
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	handler := func(context.Context, any) (any, error) { return nil, handlerErr }

	_, err := logUnary(log)(ctx, nil, &grpc.UnaryServerInfo{FullMethod: method}, handler)
	if !errors.Is(err, handlerErr) {
		t.Fatalf("interceptor changed the error: %v", err)
	}

	var lines []map[string]any
	for _, raw := range bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n")) {
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("log line is not JSON: %s", raw)
		}
		lines = append(lines, m)
	}
	return lines
}

func TestLogUnaryRecordsRequestIDFromGateway(t *testing.T) {
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs(requestIDKey, "req-42"))
	lines := callLogged(t, ctx, matchmakingv1.MatchmakingService_CreateTicket_FullMethodName,
		status.Error(codes.AlreadyExists, "dup"))

	if len(lines) != 1 {
		t.Fatalf("log lines = %d, want 1", len(lines))
	}
	got := lines[0]
	if got["request_id"] != "req-42" || got["code"] != "AlreadyExists" || got["level"] != "INFO" {
		t.Errorf("log = %v, want request_id=req-42 code=AlreadyExists level=INFO", got)
	}
}

func TestLogUnaryLowersSuccessfulPollingToDebug(t *testing.T) {
	lines := callLogged(t, context.Background(), matchmakingv1.MatchmakingService_GetTicket_FullMethodName, nil)
	if lines[0]["level"] != "DEBUG" || lines[0]["request_id"] != "" {
		t.Errorf("log = %v, want level=DEBUG and empty request_id", lines[0])
	}

	// 폴링이라도 실패는 Info로 남긴다.
	lines = callLogged(t, context.Background(), matchmakingv1.MatchmakingService_GetTicket_FullMethodName,
		status.Error(codes.NotFound, "gone"))
	if lines[0]["level"] != "INFO" {
		t.Errorf("failed poll level = %v, want INFO", lines[0]["level"])
	}
}

func TestLogUnaryWarnsOnServerErrors(t *testing.T) {
	lines := callLogged(t, context.Background(), matchmakingv1.MatchmakingService_CancelTicket_FullMethodName,
		status.Error(codes.Internal, "boom"))
	if lines[0]["level"] != "WARN" {
		t.Errorf("level = %v, want WARN", lines[0]["level"])
	}
}
