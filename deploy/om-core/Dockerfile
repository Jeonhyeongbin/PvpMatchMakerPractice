# syntax=docker/dockerfile:1
# om-core(Open Match 2) 이미지. go.mod에 고정한 버전을 소스에서 빌드한다.
# 공식 이미지(us-docker.pkg.dev/open-match-public-images/open-match2/om-core)는 버전 태그 없이
# 최신판만 있어서, 매치메이커가 쓰는 om-core 클라이언트(go.mod의 버전)와 어긋날 수 있다.
#
# 빌드 컨텍스트는 저장소 루트다 (go.mod에서 om-core 버전을 읽는다).
#   minikube image build -t om-core:dev -f deploy/om-core/Dockerfile .
FROM golang:1.26 AS build
WORKDIR /src

# go.mod에 적힌 om-core 버전을 읽어 그 버전을 설치한다. 저장소의 다른 소스는 필요 없다.
# om-core는 cgo를 쓰지 않으므로 정적 바이너리로 빌드해 셸 없는 이미지에서 돌린다.
COPY go.mod go.sum ./
RUN v="$(go list -m -f '{{.Version}}' github.com/googleforgames/open-match2/v2)" \
 && CGO_ENABLED=0 GOBIN=/out go install -trimpath -ldflags="-s -w" "github.com/googleforgames/open-match2/v2@${v}"

# 셸도 없는 최소 이미지. nonroot 사용자(UID 65532)로 실행한다.
# om-core는 설정을 환경 변수로만 읽고 디스크에 쓰지 않는다(Kubernetes 매니페스트에서 넘긴다).
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/open-match2 /om-core

# 50581: gRPC(매치메이커가 부름), 8080: HTTP 게이트웨이(매치메이커는 쓰지 않음)
EXPOSE 50581 8080
ENTRYPOINT ["/om-core"]
