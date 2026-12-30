# syntax=docker/dockerfile:1
# 빌드 컨텍스트는 저장소 루트다 (go.mod가 루트에 있다).
#   docker build -f gateway/Dockerfile -t gateway:dev .
FROM golang:1.26 AS build
WORKDIR /src

# 모듈 다운로드를 별도 레이어로 캐시한다.
COPY go.mod go.sum ./
RUN go mod download

COPY gen/ gen/
COPY gateway/ gateway/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/gateway ./gateway/cmd/gateway

# 셸도 없는 최소 이미지. nonroot 사용자(UID 65532)로 실행한다.
# 설정은 환경 변수로만 받는다(GATEWAY_ADDR, MATCHMAKER_ADDR, RECORD_ADDR).
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/gateway /gateway

EXPOSE 8080
ENTRYPOINT ["/gateway"]
