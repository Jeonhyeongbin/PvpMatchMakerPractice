package record

import (
	"io"
	"net/http"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"

	recordv1 "github.com/Jeonhyeongbin/PvpMatchMakerPractice/gen/go/record/v1"
)

// 매치 결과 하나의 최대 크기. 플레이어가 수십 명이어도 몇 KB다.
const maxBodyBytes = 1 << 20

// HTTPHandler는 게임 서버가 매치 결과를 보내는 입구다. 본문은 SaveMatchRequest의 JSON이다.
//
// UE에는 gRPC가 없어서 저장만 HTTP로도 받는다. 게이트웨이에는 이 주소를 두지 않는다.
// 게이트웨이는 클라이언트가 쓰는 곳이라, 두면 클라이언트가 결과를 지어내 보낼 수 있다.
func (s *Server) HTTPHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/matches", func(w http.ResponseWriter, r *http.Request) {
		req := &recordv1.SaveMatchRequest{}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
		if err == nil {
			err = protojson.Unmarshal(body, req)
		}
		if err != nil {
			http.Error(w, "invalid body: "+err.Error(), http.StatusBadRequest)
			return
		}
		if _, err := s.SaveMatch(r.Context(), req); err != nil {
			st := status.Convert(err)
			http.Error(w, st.Message(), runtime.HTTPStatusFromCode(st.Code()))
		}
	})
	return mux
}
