# matchmaker (Go)

플레이어 티켓을 모아 매치를 만들고, Agones에 게임 서버를 할당받아 접속 정보를 티켓에 기록하는 gRPC 서비스.
M0에서 C#으로 검증한 설계(`v0-csharp` 태그)를 Go로 옮겼다.

- API 계약: [proto/matchmaking/v1/matchmaking.proto](../../proto/matchmaking/v1/matchmaking.proto)
- 클라이언트(UE)는 이 서비스를 직접 부르지 않고 API 게이트웨이의 HTTP/JSON 라우트를 쓴다 (M2 다음 작업).

## 실행

```powershell
go run ./services/matchmaker/cmd/matchmaker -config services/matchmaker/config/matchmaker.yaml
```

| 포트 | 용도 |
|---|---|
| 9090 | gRPC (`matchmaking.v1.MatchmakingService`, gRPC 헬스 체크, 리플렉션) |
| 8081 | `GET /healthz`, `GET /metrics` |

[grpcurl](https://github.com/fullstorydev/grpcurl)이 있으면 리플렉션으로 바로 호출할 수 있다.

```powershell
grpcurl -plaintext -d '{\"player_id\":\"p1\",\"game_mode\":\"elimination\"}' localhost:9090 matchmaking.v1.MatchmakingService/CreateTicket
```

## 테스트

```powershell
go test ./...
```

- 매칭 엔진, 티켓 서비스, Agones 응답 해석, 설정 검증, gRPC API(메모리 연결 `bufconn`)를 확인한다.
- 동시성 테스트(같은 플레이어 동시 요청, 취소와 할당 시작 경합)도 들어 있다. 경합 탐지기(`go test -race`)는 cgo가 필요해서 Linux CI에서 돌린다.

## 설정

[config/matchmaker.yaml](config/matchmaker.yaml). 경로는 `-config` 플래그나 `MATCHMAKER_CONFIG` 환경 변수로 바꾼다. 시간 값은 `500ms`, `20s`처럼 적는다.

| 항목 | 설명 |
|---|---|
| `matchmaking.queueTimeout` | 이 시간 안에 매칭되지 않은 티켓은 `EXPIRED` (기본 120s) |
| `matchmaking.idleTimeout` | 클라이언트가 이 시간 동안 `GetTicket`을 부르지 않으면 떠난 것으로 보고 `EXPIRED` (기본 30s, `0s`면 끔). 클라이언트는 이보다 짧은 간격으로 폴링해야 한다 |
| `matchmaking.gameModes.<이름>` | `minPlayers`, `maxPlayers`, `maxWait`, `fleetSelector` (GameServerAllocation의 matchLabels) |
| `allocation.mode` | `fake`: Kubernetes 없이 고정 주소. `agones`: GameServerAllocation 생성 (클러스터 안에서는 ServiceAccount, 밖에서는 kubeconfig) |
| `routing.mode` | `direct`: 게임 서버 주소를 그대로 준다. `quilkin`: 프록시 주소와 플레이어별 토큰을 준다 |

## 구조

```
services/matchmaker/
├─ cmd/matchmaker/        진입점: 설정, 의존성 연결, gRPC·HTTP 서버, 정상 종료
├─ internal/matchmaking/  티켓 상태 전이, 저장소, 게임 모드 설정, 대기열(Pool 인터페이스와 메모리 구현), 매칭 엔진, 티켓 서비스
├─ internal/allocation/   할당기 인터페이스, Fake, Agones(동적 클라이언트)
├─ internal/routing/      Direct, Quilkin 토큰 라우팅
├─ internal/server/       gRPC 핸들러(검증, 오류 → gRPC 상태), 헬스·지표 HTTP
├─ internal/config/       YAML 설정 읽기와 검증
├─ internal/metrics/      Prometheus 지표
└─ config/matchmaker.yaml
```

## 오류 규칙

| 상황 | gRPC 상태 | 게이트웨이 HTTP | 상세 |
|---|---|---|---|
| 잘못된 player_id, game_mode | `INVALID_ARGUMENT` | 400 | `google.rpc.BadRequest` |
| 활성 티켓이 이미 있음 | `ALREADY_EXISTS` | 409 | `google.rpc.ErrorInfo`의 `existing_ticket_id` |
| 티켓 없음 | `NOT_FOUND` | 404 | |
| 할당 중이거나 매칭·만료·실패로 끝난 티켓 취소 | `FAILED_PRECONDITION` | 400 | 이미 취소된 티켓을 다시 취소하면 성공 (멱등) |

## 코드 생성

proto를 고친 뒤 저장소 루트에서 실행한다. 플러그인은 `go run`으로 고정 버전을 쓰므로 따로 설치할 필요가 없다.

```powershell
go run github.com/bufbuild/buf/cmd/buf@v1.76.0 lint
```
```powershell
go run github.com/bufbuild/buf/cmd/buf@v1.76.0 generate
```
