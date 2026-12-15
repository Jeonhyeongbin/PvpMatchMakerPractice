# syntax=docker/dockerfile:1
# 빌드 컨텍스트는 저장소 루트다 (go.mod가 루트에 있다).
#   docker build -f services/matchmaker/Dockerfile -t matchmaker:dev .
FROM golang:1.26 AS build
WORKDIR /src

# 모듈 다운로드를 별도 레이어로 캐시한다.
COPY go.mod go.sum ./
RUN go mod download

COPY gen/ gen/
COPY services/matchmaker/ services/matchmaker/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/matchmaker ./services/matchmaker/cmd/matchmaker

# 셸도 없는 최소 이미지. nonroot 사용자(UID 65532)로 실행한다.
FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app
COPY --from=build /out/matchmaker /app/matchmaker
# Kubernetes에서는 ConfigMap을 /app/config에 마운트해 덮어쓴다.
COPY services/matchmaker/config/matchmaker.yaml /app/config/matchmaker.yaml

# 9090: gRPC, 8081: /healthz, /metrics, 50502: MMF(om-core가 부름)
EXPOSE 9090 8081 50502
ENTRYPOINT ["/app/matchmaker"]
