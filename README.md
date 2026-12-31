# Lyra on Agones

[![CI](https://github.com/Jeonhyeongbin/PvpMatchMakerPractice/actions/workflows/ci.yml/badge.svg)](https://github.com/Jeonhyeongbin/PvpMatchMakerPractice/actions/workflows/ci.yml)

UE5 Lyra 데디서버를 **Agones**로 운영하는 게임 백엔드 포트폴리오.
백엔드는 모두 **Go**로 작성한다. 클라이언트는 API 게이트웨이(HTTP/JSON)로 매칭을 요청하고, 서비스끼리는 **gRPC**로 통신하며, 데디서버 트래픽은 **Quilkin** 프록시를 거친다.

- 매치메이커가 플레이어를 모아 Agones에 게임 서버를 할당받는다. 티켓 상태는 Redis에서 원자적으로 바꿔, 같은 티켓을 두 번 할당하지 않는다.
- 클라이언트는 게임 서버의 실제 IP를 모른 채 Quilkin 프록시에 접속하고, 패킷 끝의 토큰으로 자기 서버에 연결된다.
- 빈 서버가 늘 2대 남도록 Agones가 게임 서버를 자동으로 늘리고 줄인다.
- 요청 하나가 게이트웨이부터 Agones 할당까지 트레이스 하나로 이어지고, 지표·로그·트레이스를 Grafana에서 본다.

자세한 구조는 [docs/architecture.md](docs/architecture.md), 마일스톤별 계획은 [docs/roadmap.md](docs/roadmap.md)를 참고. 지금 목표는 M7(관측)까지다.

## 기술 스택

| 영역 | 기술 | 상태 |
|---|---|---|
| 언어 | Go (백엔드 전체), C++ (UE) | 사용 중 |
| 게임 서버 / 클라이언트 | Unreal Engine 5 (소스 빌드), Lyra Starter Game | 사용 중 |
| API | gRPC / Protobuf (`grpc-go`), `buf`, `grpc-gateway` (HTTP/JSON), OpenAPI | M2 |
| 백엔드 서비스 | 매치메이커, 전적 서비스 (Go) | 사용 중 |
| 매칭 대기열 | Open Match 2 (om-core: 대기열과 매칭 호출, 매칭 규칙은 매치메이커 안의 MMF) | 사용 중 |
| 데이터 | Redis (`go-redis`, Lua 스크립트, 티켓 상태), PostgreSQL (`pgx`, 매치 결과와 전적) | 사용 중 |
| 오케스트레이션 | Kubernetes (minikube, `client-go`), Agones (할당, Fleet, FleetAutoscaler. 공식 Go 패키지와 UE 플러그인 사용) | 사용 중 |
| 네트워크 | Quilkin (UDP 프록시, 토큰 라우팅. 공식 UE 플러그인 사용) | 사용 중 |
| 관측 | OpenTelemetry, Prometheus, Grafana, Loki, Tempo, Alertmanager | M7 |
| 운영 | GitHub Actions (CI), Helm | 사용 중 |

## 저장소 구성

```
.
├─ .github/         CI (GitHub Actions): gofmt, vet, go test -race, buf lint·breaking, 생성 코드 확인
├─ go.mod           Go 모듈 하나로 서비스와 게이트웨이를 관리
├─ buf.yaml         proto lint·호환성 검사, buf.gen.yaml은 코드 생성 설정
├─ proto/           Protobuf 계약 (matchmaking.v1, record.v1)
├─ gen/             proto에서 생성한 Go 코드와 OpenAPI 문서 (직접 고치지 않음)
├─ gateway/        API 게이트웨이 (Go): HTTP/JSON → gRPC, OpenAPI 문서와 Swagger UI, 요청 ID
├─ services/
│  ├─ matchmaker/   매치메이커 (Go, gRPC)
│  └─ record/       전적 서비스 (Go, gRPC, PostgreSQL)
├─ unreal/          Lyra용 UE 플러그인과 패치 (Lyra 원본은 포함하지 않음)
├─ docker/          Lyra 데디서버 이미지
├─ deploy/          Helm 차트(Redis, PostgreSQL, om-core, 매치메이커, 게이트웨이, 전적 서비스, Lyra Fleet과 FleetAutoscaler, Quilkin), om-core 이미지
└─ docs/            아키텍처, 로드맵, 다른 PC에서 실행하기
```

## 진행 상황

| 마일스톤 | 내용 | 상태 |
|---|---|---|
| M0 | 매치메이커 v0 (티켓, 매칭, Agones 할당, Direct/Quilkin 라우팅). C#으로 만들었고 `v0-csharp` 태그에 보존 | ✅ 완료 |
| M1 | UE 연동 기초: 데디서버 접속, Linux 서버 패키징, 클라이언트 매칭, 데디서버 Agones 생명주기 | ✅ 완료. minikube에서 매칭 버튼 → Agones 할당 → Lyra 서버 접속(매칭된 플레이어만) → 매치 종료 → 서버 교체 → 다시 매칭까지 확인 |
| M2 | Protobuf 계약, 매치메이커를 Go gRPC 서비스로 재작성, API 게이트웨이와 OpenAPI, 개발용 인증 | 🔄 계약, Go 매치메이커, 게이트웨이 완료. 개발용 인증 남음 |
| M3 | Redis 상태 저장, Open Match 2 도입, 멱등 키, 장애 테스트 | 🔄 Redis 상태 저장, Open Match 2 연결(대기열과 매칭 호출) 완료 |
| M4 | 전적 서비스와 PostgreSQL, 데디서버의 매치 결과 보고 | ✅ 완료. minikube에서 매치가 끝나면 데디서버가 결과를 보내고, 게이트웨이로 전적(처치, 죽음, 피해량, 승패)을 조회하는 것까지 확인 |
| M5 | Helm 배포, Lyra Fleet, 게임 서버 수 자동 조절(FleetAutoscaler) | ✅ 완료. minikube에 `helm install` 한 번으로 설치하고, 서버가 2~5대로 자동 조절되는 것까지 확인 |
| M6 | Quilkin 프록시와 UE 클라이언트의 토큰 | ✅ 완료. minikube에서 클라이언트가 게임 서버 주소를 모른 채 Quilkin 주소와 토큰만으로 접속해 매치를 끝까지 진행하는 것까지 확인 |
| M7 | OpenTelemetry 파이프라인, Grafana 대시보드, 알림 규칙 | ⬜ |

M8 이후(운영 자동화와 관리자 툴, 멀티 리전, 부하 테스트)는 지금 목표 밖이다([로드맵](docs/roadmap.md#목표-밖-m7-이후)).

## 빠른 시작 (매치메이커와 게이트웨이)

Go 서비스만 띄우는 방법이다. 클라이언트와 데디서버까지 전부 띄우는 절차는 [docs/setup.md](docs/setup.md)에 있다.

```powershell
go test ./...
```
매치메이커를 띄우기 전에 Redis와 om-core를 먼저 띄운다(방법은 [매치메이커 README의 실행](services/matchmaker/README.md#실행)).

```powershell
go run ./services/matchmaker/cmd/matchmaker -config services/matchmaker/config/matchmaker.yaml
```
```powershell
go run ./gateway/cmd/gateway
```

브라우저에서 `http://127.0.0.1:8080/docs`를 열면 Swagger UI로 API를 바로 호출해 볼 수 있다.
gRPC API와 설정은 [services/matchmaker/README.md](services/matchmaker/README.md), 전적 서비스는 [services/record/README.md](services/record/README.md), HTTP API는 [gateway/README.md](gateway/README.md), UE 플러그인 적용 방법은 [unreal/README.md](unreal/README.md)를 참고.

## 라이선스와 Lyra

- Lyra Starter Game과 Unreal Engine은 Epic Games의 Unreal Engine EULA를 따르며 이 저장소에 포함하지 않는다.
- 이 저장소의 코드는 Lyra 위에 얹는 플러그인과 인프라 코드만 담고 있다. 재현하려면 Fab에서 같은 버전의 Lyra를 받아 [unreal/README.md](unreal/README.md)의 순서대로 적용한다.
- `unreal/Plugins/ThirdParty/Agones`는 [Agones](https://github.com/googleforgames/agones)의 UE 플러그인이고 Apache 2.0 라이선스를 따른다. 고친 곳은 [unreal/README.md](unreal/README.md#agones-플러그인에서-고친-곳)에 적었다.
