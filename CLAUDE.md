# CLAUDE.md

UE5 Lyra 데디서버를 Agones로 운영하는 게임 백엔드 포트폴리오다. 백엔드는 모두 Go로 작성한다.
이 파일은 어느 PC, 어느 계정에서 작업하든 같은 맥락에서 시작하려고 둔다. 자세한 내용은 아래 문서를 본다.

- 전체 소개와 진행 상황: [README.md](README.md)
- 마일스톤 계획(Open Match 2 도입 단계 포함): [docs/roadmap.md](docs/roadmap.md)
- 구조: [docs/architecture.md](docs/architecture.md), [docs/matchmaker-architecture.html](docs/matchmaker-architecture.html)
- 매치메이커 API와 설정: [services/matchmaker/README.md](services/matchmaker/README.md)

## 절대 규칙: 공개 저장소다

이 저장소는 GitHub에 공개되어 있다. 아래 내용은 코드, 문서, 커밋 메시지, 이 파일 어디에도 넣지 않는다.

- API 키, 토큰, 비밀번호, 인증서와 개인 키, kubeconfig, `.env` 파일, 클라우드 자격 증명
- 회사나 소속에 관한 정보: 회사 이름, 사내 프로젝트·도구·서버 이름, 사내 경로, 업무 메일 주소
- 개인 PC의 절대 경로(사용자 폴더 이름 등). 경로는 저장소 기준 상대 경로로 쓴다.

설정 예시에는 자리표시자(`<your-token>`)나 로컬 개발 값(`127.0.0.1`)만 쓴다. 커밋 전에 스테이징된 내용에 위 항목이 없는지 확인한다.

Lyra Starter Game과 Unreal Engine 파일은 EULA 때문에 올리지 않는다. 이 저장소에는 Lyra 위에 얹는 플러그인(`unreal/Plugins`)과 인프라 코드만 둔다.

## 사용자와 일하는 방식

- 문서, 주석, 커밋 메시지, 설명은 한국어로 쓴다.
- 사용자는 C++/C#(UE) 배경이고 Go를 배우는 중이다. Go 개념을 설명할 때는 쉬운 비유, 직접 실행해 본 작은 예제, 이 저장소의 실제 코드를 함께 든다.
- 커밋과 푸시는 사용자가 요청할 때만 한다. "스테이징만"이라고 하면 `git add`까지만 한다.
- 코드를 바꾼 뒤에는 관련 문서(README, 로드맵, 아키텍처 HTML)에 옛 이름이 남지 않았는지 함께 확인한다.

## 저장소 구성

```
.github/workflows/ci.yml       CI: gofmt, build, vet, go test -race, buf lint·breaking, gen/ 최신 여부
go.mod                         Go 모듈 하나 (서비스와 게이트웨이 공용)
proto/matchmaking/v1/, record/v1/  gRPC 계약. buf로 lint·생성
gen/                           생성 코드와 OpenAPI 문서 (직접 고치지 않음, buf generate로 다시 만듦)
                               예외: gen/openapi/embed.go만 손으로 쓴 파일 (문서를 바이너리에 넣는 go:embed)
gateway/                       API 게이트웨이: 클라이언트의 HTTP/JSON → 매치메이커, 전적 서비스 gRPC
  cmd/gateway/                 진입점: 플래그, gRPC 연결, HTTP 서버, 정상 종료
  internal/gateway/            생성된 라우트 연결, 요청 ID·접근 로그·시간 제한, /docs, /readyz
services/matchmaker/           Go 매치메이커
  cmd/matchmaker/              진입점: 설정, 구현 선택과 연결, 서버 시작, 정상 종료
  internal/matchmaking/        티켓, Store(Redis), GameModes, Engine, Service
    lua/                       Store의 Lua 스크립트 (go:embed)
  internal/allocation/         Allocator 인터페이스: Fake, Agones
  internal/routing/            Router 인터페이스: Direct, Quilkin
  internal/server/             gRPC 핸들러와 오류 변환, 헬스·지표 HTTP
  internal/openmatch/          om-core 대기열(Queue)과 MMF 서버
  internal/config/, metrics/   YAML 설정, Prometheus 지표
services/record/               전적 서비스
  cmd/record/                  진입점: DB 연결, gRPC 서버(9091), 매치 결과를 받는 HTTP 서버(8082), 정상 종료
  internal/record/             gRPC·HTTP 핸들러(Server)와 저장·조회(Store, PostgreSQL). schema.sql을 시작할 때 실행한다
docker/lyra-server/            Lyra 데디서버 이미지: 패키징 결과를 복사만 한다. 패키징·빌드·확인 방법은 그 폴더의 README
unreal/Plugins/                LyraAgones(데디서버), LyraMatchmaking(클라이언트), ThirdParty/(공식 UE 플러그인 Agones, Quilkin)
deploy/                        배포
  chart/                       Helm 차트. templates/에 redis, postgres, om-core, matchmaker, record, gateway, lyra-fleet, lyra-fleetautoscaler, quilkin
                               환경마다 달라지는 값만 values.yaml에 둔다. config_test.go가 templates/를 그대로 읽으므로 문자열 빈칸은 따옴표로 감싼다
  om-core/Dockerfile           go.mod에 고정한 버전으로 om-core 이미지를 소스에서 빌드
```

## 매치메이커 구조 핵심

- gRPC 요청 쪽(`Service`)과 매칭 루프(`Engine`, 0.5초 틱)는 서로 직접 부르지 않고 `Store`(티켓 상태, Redis)와 `Queue`(매칭 대기열, om-core)만 함께 쓴다.
- `Store`는 티켓 상태를 Redis에 둔다. 구현은 이것 하나다(메모리 구현은 없앴다). 키는 `mm:ticket:{id}`(Hash: 상태, 접속 정보, 마지막 조회 시각)와 `mm:player:{playerId}`(진행 중 티켓 ID) 둘뿐이다. 대기열(누가 기다리는지, 누구와 매칭할지)은 om-core가 맡으므로 Redis에 두지 않는다.
  - 상태를 바꾸는 메서드(`TryAdd`, `Transition`, `Assign`, `Touch`)는 `lua/`의 스크립트 하나로 실행되어 원자적이다. 동시에 일어나도 결과가 틀리지 않아야 하는 것만 Lua로 두고, 틈이 생겨도 피해가 작은 판단은 Go에서 한다(예: 엔진의 조회 끊김 검사는 `Get`으로 읽고 `Transition`으로 바꾼다). 취소와 할당 시작이 겹쳐도 하나만 성공한다. 꺼내기와 되돌리기는 상태 전이(Queued → Allocating, Allocating → Queued)로 한다.
  - 대기 티켓에는 만들 때 수명(`queueTimeout + ticketRetention`)을 걸고, 끝난 상태가 되면 보관 기간(`ticketRetention`, 300s)으로 다시 건다. 아무도 조회하지 않아 대기 상태로 남은 티켓도 결국 Redis `EXPIRE`로 지워진다. 시각은 밀리초로 저장한다(Lua 숫자는 double).
  - 스크립트가 티켓 Hash에서 읽은 값으로 키를 만들어서 Redis Cluster는 지원하지 않는다(단일 Redis 또는 Sentinel).
- 만료할 티켓을 미리 찾아다니지 않는다(om-core에는 대기 티켓을 읽는 API가 없다). 티켓을 만질 때 검사한다.
  - 조회가 `idleTimeout` 동안 끊긴 티켓: 엔진이 매치에서 꺼낼 때 Redis의 마지막 조회 시각을 `Get`으로 읽어 검사하고, `Transition`으로 Expired로 바꾸고 할당하지 않는다(om-core에서 온 티켓의 lastSeen은 생성 시각이라 다시 읽는다). 그 매치의 남은 인원이 `MinPlayers`보다 적으면 매치가 한 번 깨진다.
  - 대기 시간(`queueTimeout`)이 지난 티켓: om-core가 만료 시각에 스스로 지우고, Redis 상태는 서비스가 그 티켓을 읽을 때(`GetTicket`, 같은 플레이어의 `CreateTicket`) Expired로 바꾼다.
  - 매치에도 나오지 않고 조회도 오지 않는 티켓(혼자 기다리다 클라이언트를 끈 경우)은 아무도 만지지 않으므로, 만들 때 건 수명이 지나면 Redis가 지운다.
  - 대기 인원 지표는 MMF가 om-core에서 받은 풀의 크기로 기록한다.
- `Get`이 돌려주는 `*Ticket`은 읽은 시점의 사본이다. 서비스와 엔진은 읽기만 하고, 상태는 `Store` 메서드로만 바꾼다.
- 바꿔 끼우는 지점은 인터페이스다. 새 구현은 이 경계 뒤에 추가한다.
  - `allocation.Allocator`: `Fake` | `Agones`(Agones 공식 Go 패키지 `agones.dev/agones`의 클라이언트. UE 플러그인과 같은 버전으로 맞춘다)
  - `routing.Router`: `Direct` | `Quilkin`
  - `matchmaking.Queue`: `openmatch.Queue`(om-core) | `FakeQueue`(om-core 없이 테스트, 활성화가 바로 반영됨)
  - `Clock`: 테스트에서 가짜 시계로 시간을 돌린다
- 매칭 규칙은 `MatchFunc`(지금은 `FIFOMatch`)라는 순수 함수이고, MMF 서버(`openmatch.MMF`)가 om-core의 호출을 받아 부른다. 엔진은 `Queue.Matches`로 매치를 받아 티켓마다 Queued → Allocating 전이로 꺼낸다. 매치를 만든 뒤 취소·만료된 티켓은 전이가 실패해 빠진다. MMF는 생성 시각(같으면 티켓 ID) 순으로 매칭하므로, 할당에 실패해 되돌아온 티켓은 원래 자리(앞쪽)로 돌아간다.
- om-core에서 켜진 티켓이 Redis에서 Queued인 티켓과 같도록 맞춘다. om-core는 매치에 넣은 티켓을 스스로 끈다. 그래서 엔진의 `processMode`는 매치 받기 → 할당 → 다시 켜기 세 단계다. 할당 중에는 Redis만 바꾸고, 끝에서 받은 티켓 가운데 할당한 티켓, 전이에서 걸러진 티켓(이미 취소·만료됨), 조회가 끊겨 만료한 티켓을 뺀 나머지를 한 번에 다시 켠다. 걸러진 티켓을 켜면 매 틱 매치에 나왔다가 걸러지기를 되풀이한다. Redis를 먼저 바꾸고 om-core에 반영한다. 다시 켜지 못하면 그 티켓이 `queueTimeout`까지 매치에 나오지 않으므로 오류로 알린다. 취소한 티켓은 om-core에서 끄고, 끄지 못하면 경고만 남긴다(매치에 한 번 나왔다가 전이에서 걸러질 뿐이다).
- 도메인 오류는 `matchmaking`에서 sentinel(`ErrXxx`)이나 오류 타입으로 만들고, `server`가 gRPC 상태 코드로 번역한다.

## Go 규칙

- 단위 테스트는 코드 옆 `_test.go`에 둔다. Redis는 단위 테스트에서 miniredis(프로세스 안의 가짜 Redis)로 대신한다. 실제 Redis나 Kubernetes가 필요한 통합 테스트는 `//go:build integration` 태그를 붙여 분리한다.
- `ctx context.Context`는 첫 인자로 받고 구조체에 저장하지 않는다. `cancel`은 `defer`로 호출한다.
- Mutex는 임베딩하지 않고 소문자 `mu` 필드로 둔다. Mutex를 가진 타입은 포인터 리시버로 통일한다.
- 오래 도는 고루틴에는 `context`로 끝낼 길과 `recover` 안전망을 둔다.
- 오류는 `fmt.Errorf("어디서: %w", err)`로 감싸고 `errors.Is`/`errors.As`로 구분한다.
- `.go`, `.proto`, `.lua`, `go.mod`, `go.sum`은 LF로 고정되어 있다(`.gitattributes`).

## 빌드와 테스트

```
go build ./... && go vet ./... && go test ./...
go run ./services/matchmaker/cmd/matchmaker -config services/matchmaker/config/matchmaker.yaml
buf lint && buf generate
```

- 기본 설정은 Kubernetes 없이 가짜 할당기(`127.0.0.1:7777`)로 뜬다. gRPC 9090, HTTP(`/healthz`, `/metrics`) 8081, MMF(om-core가 부름) 50502.
- 실행하려면 Redis(`redis.addr`, 기본 `127.0.0.1:6379`)가 필요하다. 시작할 때 연결되지 않으면 바로 종료한다. 개발 PC에 다른 용도의 Redis가 있으면 그것을 쓰지 말고 Docker로 따로 띄운다. `go test`는 Redis 없이 돈다.
- 티켓을 만들려면 om-core(`openMatch.addr`, 기본 `127.0.0.1:50581`)도 떠 있어야 한다. 소스에서 빌드해 memory 모드로 띄운다(서비스 README). om-core가 없어도 시작은 되지만 `CreateTicket`이 실패한다. `go test`는 om-core 없이 돈다(`FakeQueue`).
- Windows에는 cgo용 gcc가 없어서 `go test -race`는 CI(Linux)가 돌린다. 로컬에서 보려면 WSL에서 돌린다.
- CI는 proto를 고치고 `buf generate`를 잊으면 실패한다. proto를 바꿨으면 `gen/`도 함께 커밋한다.

## 현재 위치

진행할 때마다 이 목록을 갱신한다.

- M0 완료. C# v0는 `v0-csharp` 태그에만 남아 있다.
- M2 진행 중: proto 계약, Go 매치메이커, API 게이트웨이 완료. 개발용 인증(JWT)이 남았다.
- M1(UE 연동) 완료: 엔진 5.8.4 소스 빌드와 A(에디터 서버로 접속) 완료. 두 플러그인을 정션으로 Lyra에 연결해 빌드했고, 서버에는 `LyraAgones`만, 클라이언트에는 `LyraMatchmaking`만 로드되는 것을 확인했다. B(클라이언트 매칭 플러그인)도 완료: `ULyraMatchmakingSubsystem`이 게이트웨이의 HTTP/JSON으로 티켓을 만들고 2초마다 조회해, `MATCHED`면 `ClientTravel`로 접속한다. 메인 메뉴의 버튼(위젯 블루프린트 `W_Matchmaking`, C++ 부모 `ULyraMatchmakingWidget`)과 콘솔 명령(`Matchmake <모드> <아이디>`, `CancelMatchmaking`)이 같은 함수를 부른다. 요청은 자동으로 다시 보내지 않는다(플레이어가 다시 누르면 409로 기존 티켓을 이어받는다). 조회·취소 응답은 요청할 때의 티켓 ID를 묶어 두고 지금 티켓과 다르면 무시한다. 위젯은 Lyra 메뉴보다 아래층에 둔다(`AddToPlayerScreen`, `AddToViewport`는 항상 위에 그려져 설정 화면을 가린다). 클라이언트 두 개가 한 매치로 같은 에디터 데디서버에 들어가는 것까지 확인했다. C-1(데디서버의 Ready, Health)도 완료: SDK 서버와의 통신은 Agones 공식 UE 플러그인 1.54(`UAgonesSubsystem`)가 맡고, `ULyraAgonesSubsystem`은 언제 부를지만 정한다. 플러그인의 자동 Ready는 끄고(`FLyraAgonesModule`), 첫 맵의 Experience 로드가 끝나면 `Connect()`를 한 번 부른다(SDK 서버가 응답할 때까지 5초마다 확인한 뒤 Ready). 할당된 뒤에 Ready를 다시 보내면 빈 서버로 돌아가므로 한 번만 보낸다. 플러그인에서 고친 줄에는 `[수정됨` 주석이 있다(`unreal/README.md`에 목록). A-Linux도 완료: Linux 서버를 패키징해 `docker/lyra-server` 이미지로 만들었고, 컨테이너에서 Ready·Health, Windows 클라이언트 접속, `SIGTERM` 정상 종료를 확인했다(실제 Agones에서도 뒤에 확인). 이미지에 `ca-certificates`가 없으면 `LyraServer`가 종료 마지막에 `Signal 11`로 죽는다. 게이트웨이 매니페스트(`deploy/chart/templates/gateway.yaml`, `gateway/Dockerfile`)도 넣었고, minikube에서 게이트웨이를 거쳐 Agones 할당까지 확인했다(게임 서버는 `simple-game-server`). minikube의 노드 IP가 Windows에서 닿지 않아서, minikube를 만들 때 UDP 7000~7019를 `127.0.0.1`에 열고(`deploy/README.md`) Agones가 그 범위만 쓰게 했다. 매치메이커는 `routing.direct.publicHost`로 노드 IP 대신 `127.0.0.1`을 준다. Windows에서 보낸 UDP가 할당된 `simple-game-server`까지 가고 응답이 오는 것을 확인했다. `deploy/chart/templates/lyra-fleet.yaml`(서버 2대, `elimination`만)로 Lyra 서버를 띄워, 클라이언트 두 개가 매칭 버튼 → 게이트웨이 → 매치메이커 → Agones 할당을 거쳐 같은 서버에 접속하는 것까지 확인했다. C-2도 완료: `ULyraAgonesSubsystem`이 Ready를 보낸 뒤 공식 플러그인의 `WatchGameServer`(WebSocket)로 구독해, `Allocated`가 되면 어노테이션 `matchmaker/players`를 `AllowedPlayers`에 보관한다. C-3도 완료: 클라이언트는 메인 메뉴에 입력한 아이디(영문 소문자·숫자 20자까지, 비밀번호 없음)로 매칭하고 같은 값을 엔진의 플레이어 ID로 정하며(`SetCachedUniqueNetId`. Lyra가 메뉴에서 PC 단위 ID로 되돌리므로 매칭할 때마다 정한다), 서버는 `OnGameModePreLoginEvent`에서 그 ID가 `AllowedPlayers`에 없으면 거부한다(할당 전에는 모두 거부). SDK 서버에 연결된 뒤(`HandleConnected`)부터 검사하므로, 직접 띄운 서버에는 아무나 접속할 수 있다. C-4도 완료: 할당된 서버는 매치가 끝나거나(Lyra는 매치 뒤 맵을 다시 연다. 다 열린 뒤 불리는 `PostLoadMapWithWorld`에서 요청한다. 옮기는 도중에 종료하면 Lyra 코드에서 `Signal 11`로 죽는다) 60초 동안 플레이어가 없으면(5초마다 `GetNumPlayerControllers()` 확인. 아무도 안 들어온 경우와 모두 나간 경우를 한 규칙으로 처리) `Shutdown()`을 부른다. Fleet은 `?NumBots=0`으로 띄워 매칭된 플레이어끼리만 겨루게 한다. C-5도 완료: `deploy/README.md`대로 다시 올려 매칭 → 접속 → 매치 종료 → 서버 교체 → 같은 클라이언트로 다시 매칭까지 한 번에 확인했다. C-6도 완료: Lyra는 플레이어 없이도 매치를 시작하고 제한 시간(12분)이 지나면 끝내므로, 할당되면 맵을 다시 열어(`ServerTravel`) 매치를 처음부터 시작한다. 할당 뒤 맵이 처음 열리면 매치의 시작(`bMatchStarted`), 두 번째는 끝이다.
- Open Match 2 도입 0, 1, 2단계 완료: 게임 모드 설정을 `GameModes`로, 매칭 규칙을 순수 함수 `FIFOMatch`로 분리했다(이때 만든 `Pool` 인터페이스는 Redis 이전에서 없앴다). 2단계는 om-core를 소스에서 빌드해 memory 모드로 띄우고 일회용 데모로 동작만 확인했다(Docker 불필요, 저장소 코드 변경 없음). om-core에는 대기 티켓을 읽는 API가 없어 매치메이커 연결은 MMF 분리와 함께 3단계에서 한다. 확인한 동작은 로드맵의 "Open Match 2 도입" 절에 있다.
- 하트비트 만료 추가: `GetTicket` 조회가 하트비트다. `idleTimeout`(기본 30s) 동안 조회가 없는 대기 티켓은 매치에 나왔을 때 할당하지 않고 `Expired`로 정리한다(3c부터). 인증이 생기면 티켓 주인의 조회만 하트비트로 셀지 정한다.
- 할당 호출에 `allocationTimeout`(기본 10s)을 걸었다. 할당에 성공하지 못하면 이유(빈 서버 없음, 오류, 시간 초과)와 상관없이 대기열의 원래 자리로 돌려보내고 `noCapacityBackoff`만큼 쉰다. 실패가 계속되면 `queueTimeout`이 지나 om-core가 티켓을 지우고, 조회할 때 `EXPIRED`가 된다. 오류 횟수(`maxAllocationErrors`)는 없앴다. 할당기 안의 재시도와 회로 차단기는 만들지 않기로 했다(이유는 로드맵의 M3). 할당 실패로 `FAILED`가 되는 경로는 없다.
- CI(GitHub Actions) 추가.
- 티켓과 대기열을 Redis로 옮겼다(M3의 첫 작업). R1(`Store`와 Lua 스크립트), R2(엔진·서비스 전환, 메모리 Store·`Pool` 삭제), R4(`deploy/chart/templates/redis.yaml`, 문서 갱신) 완료. R3(Allocating에 갇힌 티켓 정리)은 하지 않기로 했다(3c에서 대기 티켓에 건 수명으로 결국 지워진다). 다음 후보는 OM2 3단계(MMF 분리와 매치메이커 연결).
- OM2 3단계 완료. 3a: `matchmaking.Queue` 인터페이스와 om-core 구현(`openmatch.Queue`, `openmatch.MMF`). 티켓 ID는 om-core가 만든 값을 그대로 매치메이커 티켓 ID로 쓴다(짐작할 수 있는 값이라 인증이 생기면 티켓 주인만 조회·취소하게 막는다). 3b-2: `openMatch` 설정과 MMF gRPC 서버(50502, 스트림 패닉 복구). 3b-3: 테스트용 `FakeQueue`(om-core 내부는 흉내 내지 않고 `Queue` 인터페이스의 약속만 지킨다. om-core는 CI에서 돌지 않아 서비스·엔진 단위 테스트가 이것을 쓴다). 3b-4: 서비스가 `Queue`를 쓴다. `CreateTicket`은 om-core에 꺼진 티켓을 만들고, 그 ID로 Redis에 저장한 뒤, 마지막에 켠다. 켜지 못하면 `FAILED`로 끝낸다(지금 `FAILED`로 가는 유일한 경로). 취소하면 om-core 티켓도 끈다(실패해도 취소는 성공). om-core에는 티켓을 지우는 API가 없어서 꺼진 티켓은 `queueTimeout` 뒤 om-core가 지운다. 3b-5: 엔진이 `Queue.Matches`(om-core → MMF)로 매치를 받는다. 할당하지 못한 티켓은 틱 끝에서 한 번에 다시 켠다(할당한 티켓과 전이에서 걸러진 티켓은 빼고). 만료한 티켓은 om-core에서 끈다. Redis 대기열은 만료 검사와 대기 인원 지표에만 쓴다. `docs/matchmaker-architecture.html`도 이 흐름(om-core와 MMF, 틱마다 세 단계)으로 고쳤다. 3b-6: `openmatch/flow_integration_test.go`(`integration` 태그)가 실제 om-core 위에서 서비스와 엔진을 `main.go`처럼 연결해 생성 → 매칭 → 할당, 취소, 할당 실패 뒤 다시 매칭, 만료를 확인한다. 취소 테스트에서는 om-core 반영이 늦어 취소한 티켓이 매번 매치에 나오므로, 전이 거르기와 "걸러진 티켓은 다시 켜지 않음"까지 실제로 돈다. 3c: Redis 대기열(`mm:queue`, `mm:seq`, `Store.Queued`, Lua의 대기열 코드)을 없앴다. 원래 계획대로 대기열은 om-core만 맡는다. 3c-1: 대기 인원 지표는 MMF가 풀 크기로 기록한다. 3c-2: 조회 끊김은 엔진이 매치에서 꺼낼 때 Go로 검사한다(`expire_if_idle.lua`와 `Store.ExpireIfIdle`은 지웠다). 3c-3: 대기 시간 초과는 서비스가 티켓을 읽을 때 검사하고, 대기 티켓 키에는 `queueTimeout + ticketRetention` 수명을 건다. 3c-4: Redis 대기열 코드와 테스트를 지우고 문서를 고쳤다. `Touch`는 Lua로 둔다(Go에서 `HSET`으로 바꾸면 방금 만료되어 지워진 키를 수명도 상태도 없이 다시 만들 수 있다). om-core 없이 도는 설정 모드는 두지 않는다(로컬 실행도 om-core를 띄운다). 3d: 배포 매니페스트에 om-core를 넣었다. 3d-1: `deploy/om-core/Dockerfile`(공식 이미지는 버전 태그가 없어 `go.mod`에 고정한 버전을 소스에서 빌드, distroless nonroot). 3d-2: `deploy/chart/templates/om-core.yaml`(memory 모드 한 대, 업데이트는 Recreate, 헬스 체크 API가 없어 50581 TCP 검사, Service `om-core:50581`). 3d-3: 매치메이커 매니페스트에 `openMatch`(`om-core:50581`, `http://matchmaker`, 50502)와 MMF 포트를 넣고, 설정의 주소들이 매니페스트의 Service와 맞는지 `config_test.go`가 확인한다. 3d-4: 문서. 클러스터 확인은 뒤에 했다(아래 minikube 확인). 3e: 로드맵(3단계 완료), `docs/architecture.md`(om-core와 Redis를 그림과 표에), README(기술 스택과 진행 상황)를 정리했다.
- 리뷰 반영(3c 뒤): om-core에서 매치를 받는 호출(`Queue.Matches`)에 `matchTimeout`(기본 5s)을 걸었다. `RunOnce`는 모든 모드를 기다리므로 제한이 없으면 om-core가 멈출 때 매칭 루프 전체가 멈췄다. `CreateTicket`은 om-core에 티켓을 만들기 전에 `Store.ActiveTicket`으로 진행 중인 티켓을 찾아 바로 거절한다(거절할 때마다 om-core에 꺼진 티켓이 `queueTimeout`까지 쌓였다). 동시에 온 요청은 여전히 `TryAdd`가 막는다.
- API 게이트웨이 추가: 생성된 grpc-gateway 라우트, 요청 ID(`X-Request-Id` → 메타데이터 `x-request-id`) 전파, 요청별 시간 제한(504), `/docs`(Swagger UI), `/readyz`. 게이트웨이는 매치메이커 `internal`을 import할 수 없어서 생성된 gRPC 인터페이스로만 테스트한다.
- minikube 확인: Redis·om-core·매치메이커와 Agones 1.42(테스트 게임 서버 `simple-game-server` Fleet)를 올려, 티켓 생성 → om-core가 MMF 호출 → Agones 할당 → `MATCHED`와 접속 주소, 빈 서버가 없을 때 대기열로 돌아갔다가 Fleet을 늘리면 매칭되는 것까지 확인했다. 확인용 Fleet은 저장소에 넣지 않았다.
- 목표는 M7까지다. M8 이후(운영 자동화와 관리자 툴, 멀티 리전, 부하 테스트)는 로드맵의 "목표 밖" 절에 남겼다. 리더 선출과 OM2 비교 ADR(OM2 4단계)은 하지 않기로 했다. 매치메이커는 한 대로 둔다.
- M5 완료: FleetAutoscaler(Buffer 정책) 완료. `deploy/chart/templates/lyra-fleetautoscaler.yaml`이 빈 서버 2대를 남기고 전체 5대까지 조절한다(Agones가 30초마다 확인). Go 코드 변경은 없다. minikube에서 24명이 세 매치를 요청해 서버가 5대까지 늘고, 할당된 서버들이 종료하면(접속한 플레이어가 없어서) 2대로 돌아오는 것을 확인했다.
- 웹훅 오토스케일러는 만들지 않기로 했다. Buffer 정책만으로 충분하다(이유는 로드맵의 M5).
- Helm 차트(`deploy/chart`)로 `helm install lyra deploy/chart` 한 번에 설치한다. Fleet에는 `replicas`를 적지 않는다(FleetAutoscaler가 채우는 값이라, 적으면 서버 수가 바뀐 뒤 `helm upgrade`가 충돌 오류로 실패한다. 직접 확인했다).
- M4 완료(세션 서비스를 전적 서비스로 줄였다. 이유는 로드맵의 M4). 1단계 완료: `services/record`의 `Store`가 매치 결과를 PostgreSQL에 저장하고 전적을 조회한다. 같은 매치는 `match_id` 기본 키로 한 번만 저장한다. 하는 일이 거의 SQL이라 실제 PostgreSQL이 필요한 통합 테스트만 있고(`integration` 태그, 방법은 테스트 파일 머리말), CI에서도 돈다. 마이그레이션 도구는 쓰지 않는다. 2단계 완료: `record.v1` 계약(`SaveMatch`, `GetPlayerStats`)과 실행되는 서비스(`cmd/record`)를 만들고 게이트웨이에 연결했다(`GET /v1/players/{playerId}/stats`). 전적 서비스가 없어도 매칭은 되어야 하므로 게이트웨이의 `/readyz`는 매치메이커만 본다. OpenAPI 문서는 `buf.gen.yaml`의 `strategy: all`로 두 서비스를 하나로 합친다(빼면 한 서비스의 문서만 남는다). 3단계 완료: `ULyraAgonesSubsystem`이 맵을 옮기기 직전(`FWorldDelegates::OnSeamlessTravelStart`, 점수가 남아 있는 마지막 시점)에 플레이어별 처치·죽음·승패를 모아 `RECORD_URL`의 `/v1/matches`로 보내고, 응답을 받거나 5초가 지나면 종료를 요청한다(맵이 다 열린 뒤라는 조건은 그대로). 승패는 팀 점수가 가장 높은 팀(동점이면 없음). 다시 보내지는 않는다. 데디서버는 게이트웨이를 거치지 않고 전적 서비스의 HTTP(8082)로 바로 보낸다. 게이트웨이는 클라이언트가 쓰는 곳이라 저장 주소를 두면 클라이언트가 결과를 지어낼 수 있어서, `SaveMatch`에는 `option (google.api.http)`를 붙이지 않는다. Windows에서 로컬 SDK 서버의 `/allocate`로 할당 상태를 만들어 확인했다. 4단계 완료: 차트에 `postgres.yaml`(StatefulSet 한 대, 디스크 1Gi, `helm uninstall`로도 디스크는 남는다)과 `record.yaml`을 넣고, 게이트웨이에 `RECORD_ADDR`, Fleet에 `RECORD_URL`을 넣었다. 주소가 Service와 맞는지는 `config_test.go`가 확인한다. minikube에서 두 매치를 진행해 전적이 더해지는 것, 전적 서비스와 DB Pod를 지웠다 다시 띄워도 전적이 남는 것을 확인했다.
- M4 5단계도 완료(중간에 나간 플레이어와 피해량 기록). 전적 서비스는 완료: `match_players`에 `damage_dealt`, `damage_taken`을 넣었다. 이미 있는 테이블에는 `schema.sql`의 `ALTER TABLE ... ADD COLUMN IF NOT EXISTS`가 넣는다(예전 결과는 0). 나간 플레이어 기록도 완료: `ULyraAgonesSubsystem`이 `OnGameModeLogoutEvent`(Lyra가 점수를 지우기 직전)에서 점수를 `Results`에 더해 두고, 끝까지 남지 않은 플레이어는 패배로 보낸다. 다시 들어온 플레이어는 앞의 점수와 합친다. 모두 나가면 60초 뒤 결과를 보내고 종료한다. 모두 나간 팀은 점수가 높아도 이기지 못한다. 피해량도 완료: Lyra의 피해 메시지(`Lyra.Damage.Message`)를 받아 `Results`에 더한다. 스스로 입은 피해는 세지 않고, 남은 체력보다 큰 피해는 남은 체력까지만 센다(쓰러진 뒤 맞은 총알에도 메시지가 온다). 총과 수류탄으로 확인했다. Linux 서버 이미지를 다시 만들어 minikube에서도 확인했다: 한 명이 도중에 나간 판, 모두 나간 판, 예전 테이블에 피해량 열이 더해지고 기존 전적이 남는 것.
- M6(Quilkin) 완료. 1단계: 매치메이커가 플레이어마다가 아니라 매치마다 토큰을 하나 만든다(`routing.Quilkin`). Quilkin 2026.12.0은 어노테이션 `quilkin.dev/tokens`의 값 전체를 토큰 하나로 읽어서, 쉼표로 이어 붙이면 해석하지 못한다. 매치에 없는 플레이어는 지금처럼 데디서버가 `AllowedPlayers`로 거부한다. 2단계 완료: `deploy/chart/templates/quilkin.yaml`. 같은 이미지를 공식 예제처럼 두 Deployment로 띄운다: `quilkin-control-plane`(할당된 GameServer를 지켜보다가 프록시에 알려 줌)과 `quilkin-proxy`(패킷을 넘김). 한 프로세스로 합치면 떠 있는 동안 새로 할당된 서버로 패킷이 가지 않는다(Agones에서 읽은 변경이 그 프로세스의 토큰 표에 들어가지 않는다. 직접 확인했다). 둘을 잇는(Service `quilkin-control-plane:7800`) `--service.xds`, `--provider.xds.endpoints`는 이 버전의 `--help`에는 나오지 않는 숨은 옵션이다. 패킷 끝은 공식 UE 플러그인과 같은 모양(토큰 16바이트, 버전 1바이트)으로 정했다. 프록시는 노드의 7000 포트를 쓰고 Agones는 7001~7019를 쓴다. minikube에서 테스트 서버(`simple-game-server`)로 토큰마다 맞는 서버로 가는 것, 토큰이 없거나 틀리면 버리는 것, 컨트롤 플레인이 내려가도 이미 받은 토큰은 계속 넘기고 다시 뜨면 새 토큰도 받는 것을 확인했다. 3단계 완료: 토큰은 Quilkin 공식 UE 플러그인(`ThirdParty/Quilkin`, v2026.12.0)이 붙인다(직접 짜는 대신 공식을 쓰기로 했다). 클라이언트 전용(`ClientOnly`)으로 바꿨고, 고친 곳은 `unreal/README.md`에 있다. 플러그인은 엔진의 기본 소켓 시스템으로 만드는 소켓을 모두 감싸고, 소켓을 만드는 순간의 토큰을 쓴다. 그래서 `ULyraMatchmakingSubsystem::ConnectToServer`가 `ClientTravel` 전에 토큰을 넘기고 켠다(토큰이 비어 있으면 끔). 메인 메뉴로 돌아오면 끈다(계속 켜 두면 Lyra 메뉴의 방 만들기·찾기로 접속할 때도 토큰이 붙는다). 가짜 게이트웨이로 토큰을 주고, 실제 클라이언트가 Quilkin(7000)을 거쳐 minikube의 Lyra 서버에 접속하는 것과 토큰 없는 결과로 바로 접속하는 것을 확인했다. 4단계 완료: 차트의 매치메이커를 `routing.mode: quilkin`(`publicHost`, 포트 7000)으로 바꿨다. `direct`는 로컬 실행의 기본값으로 남는다. 포트와 토큰 크기가 `quilkin.yaml`과 맞는지는 `config_test.go`가 확인한다(어긋나면 매칭은 되고 접속만 되지 않는다). ConfigMap만 바뀌면 매치메이커가 다시 뜨지 않으므로 `kubectl rollout restart deployment/matchmaker`를 한다. minikube에서 클라이언트 두 개로 두 매치를 확인했다: 매칭 → Quilkin으로 접속 → 전투 → 매치 종료 → 전적 저장 → 새 토큰으로 다시 매칭, 두 번째 매치는 제한 시간(12분)까지 끊기지 않았다.
- 개발용 인증은 실제 가입·로그인과 함께 하기로 미뤘다.
