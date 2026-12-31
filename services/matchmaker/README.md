# matchmaker (Go)

플레이어 티켓을 모아 매치를 만들고, Agones에 게임 서버를 할당받아 접속 정보를 티켓에 기록하는 gRPC 서비스.
M0에서 C#으로 검증한 설계(`v0-csharp` 태그)를 Go로 옮겼다.

- API 계약: [proto/matchmaking/v1/matchmaking.proto](../../proto/matchmaking/v1/matchmaking.proto)
- 클라이언트(UE)는 이 서비스를 직접 부르지 않고 [API 게이트웨이](../../gateway/README.md)의 HTTP/JSON 라우트를 쓴다.
- 게이트웨이가 gRPC 메타데이터 `x-request-id`로 넘긴 요청 ID를 호출 로그(`grpc call`)에 남긴다. GetTicket 폴링 성공은 Debug로 남긴다.

## 실행

티켓 상태(상태, 접속 정보, 마지막 조회 시각)는 Redis에 둔다. 먼저 Redis를 띄운다. 시작할 때 Redis에 연결되지 않으면 매치메이커는 바로 종료한다.

```powershell
docker run --rm -p 6379:6379 redis:7
```

이미 6379 포트를 쓰는 Redis가 있으면 `-p 6380:6379`처럼 다른 포트로 띄우고 설정의 `redis.addr`을 `127.0.0.1:6380`으로 바꾼다. 키는 모두 `mm:`으로 시작한다.

티켓 대기열과 매칭은 Open Match 2(om-core)가 맡으므로 om-core도 띄운다. 빌드와 실행 방법은 아래 [통합 테스트](#open-match-2om-core-통합-테스트)와 같다(gRPC 50581). om-core가 없어도 매치메이커는 시작하지만 `CreateTicket`이 `INTERNAL` 오류를 돌려주고, 매칭 루프는 틱마다 오류 로그를 남긴다.
minikube에 올릴 때도 Redis, om-core와 함께 올린다. 순서와 명령은 [deploy/README.md](../../deploy/README.md)에 있다.

```powershell
go run ./services/matchmaker/cmd/matchmaker -config services/matchmaker/config/matchmaker.yaml
```

| 포트 | 용도 |
|---|---|
| 9090 | gRPC (`matchmaking.v1.MatchmakingService`, gRPC 헬스 체크, 리플렉션) |
| 8081 | `GET /healthz`, `GET /metrics` |
| 50502 | MMF gRPC 서버 (om-core가 부르는 `MatchMakingFunctionService`) |

[grpcurl](https://github.com/fullstorydev/grpcurl)이 있으면 리플렉션으로 바로 호출할 수 있다.

```powershell
grpcurl -plaintext -d '{\"player_id\":\"p1\",\"game_mode\":\"elimination\"}' localhost:9090 matchmaking.v1.MatchmakingService/CreateTicket
```

## 테스트

```powershell
go test ./...
```

- 매칭 엔진, 티켓 서비스, Redis 저장소와 Lua 스크립트, Agones 응답 해석, 설정 검증, gRPC API(메모리 연결 `bufconn`)를 확인한다.
- Redis는 [miniredis](https://github.com/alicebob/miniredis)(프로세스 안에서 도는 가짜 Redis)로 대신하므로 테스트에는 Redis나 Docker가 필요 없다.
- 동시성 테스트(같은 플레이어 동시 요청, 취소와 할당 시작 경합)도 들어 있다. 경합 탐지기(`go test -race`)는 cgo가 필요해서 Linux CI([ci.yml](../../.github/workflows/ci.yml))에서 돌린다.

### Open Match 2(om-core) 통합 테스트

실제 om-core가 있어야 하는 테스트는 `internal/openmatch`에 두고 `integration` 태그로 분리했다. `go test ./...`와 CI에서는 돌지 않는다.

`flow_integration_test.go`는 실제 om-core 위에서 티켓 서비스와 매칭 루프를 `main.go`처럼 연결해 돌린다. 생성 → 매칭 → 할당, 취소한 티켓 제외, 할당 실패 뒤 다시 매칭, 만료를 확인한다. Redis는 miniredis로, 할당기는 테스트용 가짜로 대신한다. 단위 테스트의 `FakeQueue`와 달리 om-core가 매치에 넣은 티켓을 스스로 끄고 켜고 끄는 일이 몇 초 늦게 반영되므로, 엔진의 틱 끝 다시 켜기와 상태 전이 거르기가 실제로 맞물리는지 여기서 본다.

om-core는 Go 프로그램 하나라 소스에서 빌드해 띄운다. 버전은 `go.mod`에 고정한 것을 쓴다. `memory` 모드는 상태를 프로세스 메모리에만 두므로 Redis와 Docker가 필요 없다. 저장소 루트의 PowerShell에서:

```powershell
$v = go list -m -f '{{.Version}}' github.com/googleforgames/open-match2/v2
$env:GOBIN = "$env:TEMP\om-core"; go install "github.com/googleforgames/open-match2/v2@$v"; Remove-Item Env:GOBIN
$env:OM_STATE_STORAGE_TYPE = "memory"; $env:OM_OTEL_SIDECAR = "false"; $env:OM_LOGGING_FORMAT = "text"; $env:PORT = "18080"
& "$env:TEMP\om-core\open-match2.exe"
```

om-core가 gRPC 50581에 뜨면 다른 터미널에서:

```powershell
go test -tags integration ./services/matchmaker/internal/openmatch
```

- 테스트가 MMF를 127.0.0.1의 빈 포트에 띄우고, om-core가 `http://127.0.0.1`로 접속한다. om-core 주소는 `OM_CORE_ADDR`, om-core가 부를 MMF 주소는 `OM_MMF_HOST`로 바꾼다.
- om-core의 활성화·비활성화·만료는 반영까지 몇 초 걸려서 테스트가 30초쯤 걸린다.
- memory 모드 om-core는 실행 사이에 티켓이 남는다. 테스트는 실행마다 다른 게임 모드 이름(`it-<시각>`)을 써서 이전 티켓과 섞이지 않게 한다.

## 설정

[config/matchmaker.yaml](config/matchmaker.yaml). 경로는 `-config` 플래그나 `MATCHMAKER_CONFIG` 환경 변수로 바꾼다. 시간 값은 `500ms`, `20s`처럼 적는다.

| 항목 | 설명 |
|---|---|
| `matchmaking.queueTimeout` | 이 시간 안에 매칭되지 않은 티켓은 `EXPIRED` (기본 120s). om-core가 이때 티켓을 지우고, Redis의 상태는 `GetTicket`으로 조회할 때(또는 같은 플레이어가 다시 참가할 때) 바뀐다. 아무도 조회하지 않는 티켓은 `queueTimeout + ticketRetention`이 지나면 Redis `EXPIRE`로 지워진다. om-core 티켓의 수명으로도 쓰므로 om-core의 티켓 TTL(`OM_CACHE_TICKET_TTL_MS`, 기본 10분)보다 짧아야 한다. 길면 om-core가 티켓 생성을 거절한다 |
| `matchmaking.idleTimeout` | 클라이언트가 이 시간 동안 `GetTicket`을 부르지 않으면 떠난 것으로 본다 (기본 30s, `0s`면 끔). 그 티켓이 매치에 나오면 매칭 루프가 꺼낼 때 서버를 할당하지 않고 `EXPIRED`로 만든다. 같은 매치의 남은 인원이 `minPlayers`보다 적으면 그 매치는 깨지고 남은 플레이어는 다음 매칭을 기다린다. 클라이언트는 이보다 짧은 간격으로 폴링해야 한다 |
| `matchmaking.ticketRetention` | 끝난 티켓을 지우기 전까지 보관하는 시간. 이 시간 안에는 `GetTicket`으로 결과를 볼 수 있다 (기본 300s, 1초 이상). Redis `EXPIRE`로 지운다 |
| `matchmaking.allocationTimeout` | Agones 할당 호출 한 번을 기다리는 최대 시간 (기본 10s). 넘으면 실패로 보고 플레이어를 대기열로 돌려보낸다. Kubernetes API가 멈춰도 매칭 루프가 함께 멈추지 않게 한다 |
| `matchmaking.matchTimeout` | om-core에서 한 게임 모드의 매치를 받는 호출 한 번을 기다리는 최대 시간 (기본 5s). 넘으면 그때까지 받은 매치만 처리하고 다음 틱에 다시 요청한다. om-core가 응답하지 않아도 매칭 루프 전체가 함께 멈추지 않게 한다 |
| `matchmaking.noCapacityBackoff` | 할당에 성공하지 못했을 때 그 모드의 할당을 쉬는 시간 (기본 2s). 빈 서버 없음, 오류, 시간 초과 모두 같다. 실패가 계속되면 `queueTimeout`이 지난 티켓은 매치에 더 나오지 않고 `EXPIRED`가 된다 |
| `matchmaking.gameModes.<이름>` | `minPlayers`, `maxPlayers`, `maxWait`, `fleetSelector` (GameServerAllocation의 matchLabels) |
| `redis.addr`, `redis.db` | 티켓 상태를 두는 Redis (기본 `127.0.0.1:6379`, DB 0). 비밀번호는 파일에 적지 않고 환경 변수 `REDIS_PASSWORD`로 넘긴다. Redis Cluster는 지원하지 않는다 |
| `openMatch.addr` | Open Match 2(om-core) gRPC 주소 (기본 `127.0.0.1:50581`). 티켓을 만들고 켜고 끌 때, 매칭 루프가 매치를 요청할 때 부른다. om-core는 매치를 만들 때 아래 MMF 서버를 부른다 |
| `openMatch.mmfHost`, `openMatch.mmfPort` | om-core가 MMF 서버에 접속할 주소 (기본 `http://127.0.0.1`, `50502`). om-core가 URL로 읽어서 `mmfHost`에는 스킴을 붙인다. 매치메이커는 `mmfPort`로 MMF 서버를 연다. 클러스터에서는 매치메이커 Service 주소(`http://matchmaker`)를 쓴다 |
| `allocation.mode` | `fake`: Kubernetes 없이 고정 주소. `agones`: GameServerAllocation 생성 (클러스터 안에서는 ServiceAccount, 밖에서는 kubeconfig) |
| `routing.mode` | `direct`: 게임 서버 주소를 그대로 준다. `quilkin`: 프록시 주소와 매치의 토큰을 준다 |
| `routing.direct.publicHost` | 비어 있지 않으면 노드 IP 대신 이 주소를 준다(포트는 그대로). 노드 IP가 PC에서 닿지 않을 때 쓴다 |
| `routing.quilkin.publicHost`, `routing.quilkin.publicPort` | 클라이언트가 접속할 Quilkin 프록시의 주소와 포트. minikube에서는 `127.0.0.1`, `7000` |
| `routing.quilkin.tokenLengthBytes`, `routing.quilkin.tokenAnnotation` | 토큰의 크기(기본 16)와 GameServer에 적을 어노테이션 이름(기본 `quilkin.dev/tokens`). 크기는 Quilkin의 필터 설정과 같아야 한다 |

## 구조

```
services/matchmaker/
├─ cmd/matchmaker/        진입점: 설정, 의존성 연결, gRPC·MMF·HTTP 서버, 정상 종료
├─ internal/matchmaking/  티켓, Redis 저장소(Store, lua/ 스크립트), 게임 모드 설정, 매칭 규칙, 매칭 엔진, 티켓 서비스, 대기열 인터페이스(Queue)와 테스트용 FakeQueue
├─ internal/openmatch/    om-core 대기열(Queue)과 MMF 서버
├─ internal/allocation/   할당기 인터페이스, Fake, Agones(공식 Go 패키지)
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

## 클라이언트 연동 흐름

UE 클라이언트(`LyraMatchmaking` 플러그인)가 따르는 순서다. 클라이언트는 [게이트웨이](../../gateway/README.md)의 HTTP 경로를 부르고, 게이트웨이가 같은 이름의 gRPC 메서드로 바꾼다.

| 하는 일 | HTTP (게이트웨이) | gRPC |
|---|---|---|
| 게임 모드 목록 | `GET /v1/gamemodes` | `ListGameModes` |
| 대기열 참가 | `POST /v1/tickets` | `CreateTicket` |
| 상태 조회 (하트비트) | `GET /v1/tickets/{ticket_id}` | `GetTicket` |
| 취소 | `DELETE /v1/tickets/{ticket_id}` | `CancelTicket` |

### 티켓 상태

```
QUEUED ──매치 성사──▶ ALLOCATING ──서버 할당 성공──▶ MATCHED
  │                     └─ 빈 서버 없음, 할당 오류, 시간 초과 ──▶ QUEUED (원래 자리로)
  ├─ 취소 ──▶ CANCELLED
  └─ queueTimeout 초과(조회할 때 바뀜), 또는 idleTimeout 동안 조회 없이 매치에 나옴 ──▶ EXPIRED
```

`MATCHED`, `CANCELLED`, `EXPIRED`는 끝난 상태다. `FAILED`는 `CreateTicket`이 om-core 티켓을 켜지 못했을 때만 생긴다. 이때 `CreateTicket`은 오류를 돌려주므로 클라이언트는 이 티켓을 보지 못하고, 다시 참가할 수 있다. 끝난 티켓은 `ticketRetention`(300s) 동안 조회할 수 있고, 그 뒤에는 `NOT_FOUND`가 된다.

### 1. 참가

1. 참가 버튼을 누르는 즉시 비활성화한다. 연타로 요청이 여러 번 나가는 것을 막는다.
2. `CreateTicket`을 부르고 응답의 `ticket.ticket_id`를 저장한다.
3. 응답이 오지 않으면(타임아웃, 연결 끊김) 오류를 보여 주고 버튼을 다시 켠다. 자동으로 다시 보내지 않고, 플레이어가 다시 누르게 한다.
   - 첫 요청이 실제로는 서버에 도착했을 수 있다. 그래서 다시 참가했을 때 `ALREADY_EXISTS`(409)를 받으면 실패가 아니라 **성공**으로 본다. `google.rpc.ErrorInfo`의 `metadata["existing_ticket_id"]`를 티켓 ID로 쓰고 폴링으로 넘어간다.
4. `INVALID_ARGUMENT`(400) 같은 다른 오류도 오류를 보여 주고 버튼을 다시 켠다.

### 2. 폴링

- 티켓 ID로 `GetTicket`을 2~5초마다 부른다.
- **이 조회가 하트비트다.** `idleTimeout`(30s) 동안 조회가 없으면 서버는 클라이언트가 떠났다고 보고, 그 티켓이 매치에 나왔을 때 `EXPIRED`로 만든다. 조회가 한두 번 실패해도 30초를 넘기지 않을 만큼 짧은 간격을 쓴다.
- 응답을 받은 뒤에 다음 조회를 예약한다. 응답이 느려도 요청이 겹치지 않는다.
- 조회가 일시적으로 실패하면 다음 주기에 다시 부른다.

| 받은 상태 | 클라이언트가 할 일 |
|---|---|
| `QUEUED`, `ALLOCATING` | 계속 폴링한다. `ALLOCATING`에서 `QUEUED`로 돌아가는 것은 정상이다 (빈 서버가 없어서 대기열로 되돌아감) |
| `MATCHED` | 폴링을 멈추고 `assignment.host:port`로 접속한다. `routing_token`이 비어 있지 않으면 Quilkin 모드이므로 모든 UDP 패킷 끝에 붙인다 |
| `FAILED` | 폴링을 멈추고 `failure_reason`을 기록한다. 참가 버튼을 다시 켠다 |
| `EXPIRED` | 폴링을 멈추고 참가 버튼을 다시 켠다. 다시 참가하면 새 티켓이 생긴다 |
| `CANCELLED` | 폴링을 멈춘다 |
| `NOT_FOUND` (404) | 보관 기간이 지나 지워진 경우다. 폴링을 멈추고 참가 버튼을 다시 켠다 |

### 3. 취소

1. 취소 버튼은 티켓 ID를 받은 뒤에만 켠다. 누르면 `CancelTicket`을 부르고, 결과를 받을 때까지 폴링은 계속한다.
2. 취소는 멱등하다. 여러 번 눌러도 되고, 앞선 요청이 이미 처리됐어도 성공한다.
3. 조회와 취소의 응답은 순서가 바뀔 수 있다. 응답을 처리하기 전에 요청할 때의 티켓 ID와 지금 티켓 ID를 비교해, 다르면(이미 끝난 티켓이면) 무시한다.
4. 결과에 따라 처리한다.

| 결과 | 클라이언트가 할 일 |
|---|---|
| 성공 | 폴링을 멈추고 참가 버튼을 다시 켠다 |
| `FAILED_PRECONDITION` (400) | 이미 서버 할당이 시작됐거나 끝난 티켓이다. 취소를 포기하고 폴링을 계속해 결과를 따른다. 다시 `QUEUED`로 돌아오면 취소를 다시 시도할 수 있다 |
| `NOT_FOUND` (404) | 이미 정리된 티켓이다. 취소된 것으로 본다 |
| 응답 없음, 다른 오류 | 아직 대기열에 있다고 보고 폴링을 계속한다. 실제로는 취소됐다면 다음 조회가 `CANCELLED`를 받는다 |

## 코드 생성

proto를 고친 뒤 저장소 루트에서 실행한다. 플러그인은 `go run`으로 고정 버전을 쓰므로 따로 설치할 필요가 없다.

```powershell
go run github.com/bufbuild/buf/cmd/buf@v1.76.0 lint
```
```powershell
go run github.com/bufbuild/buf/cmd/buf@v1.76.0 generate
```
