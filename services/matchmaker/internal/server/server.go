// Package server는 matchmaking.v1 gRPC API를 매칭 도메인에 연결한다. 입력 검증과 오류 → gRPC 상태 변환을 맡는다.
package server

import (
	"context"
	"errors"
	"regexp"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/protoadapt"
	"google.golang.org/protobuf/types/known/timestamppb"

	matchmakingv1 "github.com/Jeonhyeongbin/PvpMatchMakerPractice/gen/go/matchmaking/v1"
	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/matchmaking"
)

const errorDomain = "matchmaking.v1"

// 쉼표는 GameServer 어노테이션(플레이어 목록)의 구분자라서 허용하지 않는다.
var playerIDPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

// ticketService는 핸들러가 쓰는 매칭 서비스 기능이다. 실제로는 *matchmaking.Service가 채운다.
// 테스트에서 저장소 오류를 내는 가짜로 바꿔 끼우려고 인터페이스로 받는다.
type ticketService interface {
	GameModes() []matchmaking.GameModeInfo
	Create(ctx context.Context, playerID, gameMode string) (*matchmaking.Ticket, error)
	Get(ctx context.Context, ticketID string) (*matchmaking.Ticket, error)
	Cancel(ctx context.Context, ticketID string) error
}

type Matchmaking struct {
	matchmakingv1.UnimplementedMatchmakingServiceServer
	svc ticketService
}

func New(svc ticketService) *Matchmaking { return &Matchmaking{svc: svc} }

func (m *Matchmaking) ListGameModes(context.Context, *matchmakingv1.ListGameModesRequest) (*matchmakingv1.ListGameModesResponse, error) {
	modes := m.svc.GameModes()
	res := &matchmakingv1.ListGameModesResponse{GameModes: make([]*matchmakingv1.GameMode, 0, len(modes))}
	for _, gm := range modes {
		res.GameModes = append(res.GameModes, &matchmakingv1.GameMode{
			Name:           gm.Name,
			MinPlayers:     int32(gm.MinPlayers),
			MaxPlayers:     int32(gm.MaxPlayers),
			MaxWaitSeconds: int32(gm.MaxWait.Seconds()),
		})
	}
	return res, nil
}

func (m *Matchmaking) CreateTicket(ctx context.Context, req *matchmakingv1.CreateTicketRequest) (*matchmakingv1.CreateTicketResponse, error) {
	var violations []*errdetails.BadRequest_FieldViolation
	if !playerIDPattern.MatchString(req.GetPlayerId()) {
		violations = append(violations, &errdetails.BadRequest_FieldViolation{
			Field:       "player_id",
			Description: "player_id is required and may contain only letters, digits, '_', '.', '-' (max 64).",
		})
	}
	if req.GetGameMode() == "" {
		violations = append(violations, &errdetails.BadRequest_FieldViolation{Field: "game_mode", Description: "game_mode is required."})
	}
	if len(violations) > 0 {
		return nil, badRequest(violations...)
	}

	t, err := m.svc.Create(ctx, req.GetPlayerId(), req.GetGameMode())
	var queued *matchmaking.AlreadyQueuedError
	switch {
	case err == nil:
		return &matchmakingv1.CreateTicketResponse{Ticket: toProto(t.Snapshot())}, nil
	case errors.Is(err, matchmaking.ErrUnknownGameMode):
		return nil, badRequest(&errdetails.BadRequest_FieldViolation{
			Field: "game_mode", Description: "unknown game mode '" + req.GetGameMode() + "'.",
		})
	case errors.As(err, &queued):
		return nil, withDetails(codes.AlreadyExists, err.Error(), &errdetails.ErrorInfo{
			Reason:   "PLAYER_ALREADY_QUEUED",
			Domain:   errorDomain,
			Metadata: map[string]string{"existing_ticket_id": queued.Existing.ID},
		})
	default:
		return nil, status.Error(codes.Internal, err.Error())
	}
}

func (m *Matchmaking) GetTicket(ctx context.Context, req *matchmakingv1.GetTicketRequest) (*matchmakingv1.GetTicketResponse, error) {
	t, err := m.svc.Get(ctx, req.GetTicketId())
	switch {
	case err == nil:
		return &matchmakingv1.GetTicketResponse{Ticket: toProto(t.Snapshot())}, nil
	case errors.Is(err, matchmaking.ErrTicketNotFound):
		return nil, status.Error(codes.NotFound, err.Error())
	default:
		// 저장소 오류(Redis 끊김 등)를 NotFound로 돌려주면 클라이언트가 티켓이 사라진 줄 알고
		// 폴링을 멈춘다. 잠깐의 장애일 수 있으므로 Internal로 돌려준다.
		return nil, status.Error(codes.Internal, err.Error())
	}
}

func (m *Matchmaking) CancelTicket(ctx context.Context, req *matchmakingv1.CancelTicketRequest) (*matchmakingv1.CancelTicketResponse, error) {
	switch err := m.svc.Cancel(ctx, req.GetTicketId()); {
	case err == nil:
		return &matchmakingv1.CancelTicketResponse{}, nil
	case errors.Is(err, matchmaking.ErrTicketNotFound):
		return nil, status.Error(codes.NotFound, err.Error())
	case errors.Is(err, matchmaking.ErrNotCancellable):
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	default:
		return nil, status.Error(codes.Internal, err.Error())
	}
}

func toProto(s matchmaking.Snapshot) *matchmakingv1.Ticket {
	t := &matchmakingv1.Ticket{
		TicketId:      s.ID,
		PlayerId:      s.PlayerID,
		GameMode:      s.GameMode,
		Status:        toProtoStatus(s.Status),
		CreateTime:    timestamppb.New(s.CreatedAt),
		FailureReason: s.FailureReason,
	}
	if a := s.Assignment; a != nil {
		t.Assignment = &matchmakingv1.Assignment{
			MatchId:      a.MatchID,
			Host:         a.Host,
			Port:         int32(a.Port),
			RoutingToken: a.RoutingToken,
		}
	}
	return t
}

func toProtoStatus(s matchmaking.Status) matchmakingv1.TicketStatus {
	switch s {
	case matchmaking.StatusQueued:
		return matchmakingv1.TicketStatus_TICKET_STATUS_QUEUED
	case matchmaking.StatusAllocating:
		return matchmakingv1.TicketStatus_TICKET_STATUS_ALLOCATING
	case matchmaking.StatusMatched:
		return matchmakingv1.TicketStatus_TICKET_STATUS_MATCHED
	case matchmaking.StatusFailed:
		return matchmakingv1.TicketStatus_TICKET_STATUS_FAILED
	case matchmaking.StatusCancelled:
		return matchmakingv1.TicketStatus_TICKET_STATUS_CANCELLED
	case matchmaking.StatusExpired:
		return matchmakingv1.TicketStatus_TICKET_STATUS_EXPIRED
	}
	return matchmakingv1.TicketStatus_TICKET_STATUS_UNSPECIFIED
}

func badRequest(violations ...*errdetails.BadRequest_FieldViolation) error {
	return withDetails(codes.InvalidArgument, "invalid request", &errdetails.BadRequest{FieldViolations: violations})
}

// withDetails는 상태에 google.rpc 상세를 붙인다. 게이트웨이는 이 상세를 HTTP 응답 본문의 details로 내보낸다.
func withDetails(code codes.Code, msg string, details ...protoadapt.MessageV1) error {
	st, err := status.New(code, msg).WithDetails(details...)
	if err != nil {
		// WithDetails는 code가 OK일 때만 실패한다. 여기서는 일어나지 않는다.
		return status.Error(code, msg)
	}
	return st.Err()
}
