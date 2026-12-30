# syntax=docker/dockerfile:1
# 빌드 컨텍스트는 저장소 루트다 (go.mod가 루트에 있다).
#   docker build -f services/record/Dockerfile -t record:dev .
FROM golang:1.26 AS build
WORKDIR /src

# 모듈 다운로드를 별도 레이어로 캐시한다.
COPY go.mod go.sum ./
RUN go mod download

COPY gen/ gen/
COPY services/record/ services/record/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/record ./services/record/cmd/record

# 셸도 없는 최소 이미지. nonroot 사용자(UID 65532)로 실행한다.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/record /record

# 9091: gRPC(게이트웨이가 부름), 8082: HTTP(데디서버가 매치 결과를 보냄)
EXPOSE 9091 8082
ENTRYPOINT ["/record"]
