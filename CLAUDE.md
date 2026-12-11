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
go.mod                         Go 모듈 하나 (서비스·게이트웨이·도구 공용)
proto/matchmaking/v1/          gRPC 계약. buf로 lint·생성
gen/                           생성 코드와 OpenAPI 문서 (직접 고치지 않음, buf generate로 다시 만듦)
                               예외: gen/openapi/embed.go만 손으로 쓴 파일 (문서를 바이너리에 넣는 go:embed)
gateway/                       API 게이트웨이: HTTP/JSON → 매치메이커 gRPC
  cmd/gateway/                 진입점: 플래그, gRPC 연결, HTTP 서버, 정상 종료
  internal/gateway/            생성된 라우트 연결, 요청 ID·접근 로그·시간 제한, /docs, /readyz
services/matchmaker/           Go 매치메이커
  cmd/matchmaker/              진입점: 설정, 구현 선택과 연결, 서버 시작, 정상 종료
  internal/matchmaking/        티켓, Store, GameModes, Pool, Engine, Service
  internal/allocation/         Allocator 인터페이스: Fake, Agones
  internal/routing/            Router 인터페이스: Direct, Quilkin
  internal/server/             gRPC 핸들러와 오류 변환, 헬스·지표 HTTP
  internal/config/, metrics/   YAML 설정, Prometheus 지표
unreal/Plugins/                LyraAgones(데디서버), LyraMatchmaking(클라이언트)
deploy/                        Kubernetes 매니페스트
```

## 매치메이커 구조 핵심

- gRPC 요청 쪽(`Service`)과 매칭 루프(`Engine`, 0.5초 틱)는 서로 직접 부르지 않고 `Store`와 `Pool`만 함께 쓴다.
- 바꿔 끼우는 지점은 모두 인터페이스다. 새 구현은 이 경계 뒤에 추가한다.
  - `Pool`: 대기열. 메서드는 `Add`(넣기), `Remove`(빼기, 실제로 뺀 것만 돌려줌), `List`(생성 순 명단 보기. 시각이 같으면 티켓 생성 번호 순) 세 개뿐이다. 누구를 매칭·만료할지는 Engine이 정한다. 지금은 `MemoryPool`. 다음 후보는 Open Match 2 또는 Redis 구현
  - `allocation.Allocator`: `Fake` | `Agones`
  - `routing.Router`: `Direct` | `Quilkin`
  - `Clock`: 테스트에서 가짜 시계로 시간을 돌린다
- 매칭 규칙은 `MatchFunc`(지금은 `FIFOMatch`)라는 순수 함수다. Engine이 `Pool.List`로 대기 티켓을 받아 규칙에 넘기고, 규칙이 고른 매치를 `Pool.Remove`로 꺼낸다. Open Match 2의 MMF 자리다.
- `Store`는 같은 티켓을 `byTicketID`(조회·취소용)와 `byPlayerID`(플레이어당 진행 중 티켓 하나 검사용) 두 맵으로 찾는다. 끝난 티켓도 보관 기간(`ticketRetention`, 300s) 동안 두 맵에 남고, `PurgeCompletedBefore`가 두 맵에서 함께 지운다.
- 티켓 상태는 `Store`의 메서드(`Transition`, `Assign`, `ExpireIfIdle`, `Touch`)로만 바꾼다. 서비스와 엔진은 받아 온 `*Ticket`을 읽기만 한다. Redis 구현에서는 받아 온 티켓이 사본이라 직접 바꿔도 저장되지 않기 때문이다. 메모리 Store는 `Ticket`의 소문자 메서드(`tryTransition` 등)를 불러 티켓 잠금 안에서 원자적으로 바꾼다. 취소와 할당 시작이 겹쳐도 하나만 성공한다.
- 도메인 오류는 `matchmaking`에서 sentinel(`ErrXxx`)이나 오류 타입으로 만들고, `server`가 gRPC 상태 코드로 번역한다.

## Go 규칙

- 단위 테스트는 코드 옆 `_test.go`에 둔다. 외부 환경(Redis, Kubernetes)이 필요한 통합 테스트는 `//go:build integration` 태그를 붙여 분리한다.
- `ctx context.Context`는 첫 인자로 받고 구조체에 저장하지 않는다. `cancel`은 `defer`로 호출한다.
- Mutex는 임베딩하지 않고 소문자 `mu` 필드로 둔다. Mutex를 가진 타입은 포인터 리시버로 통일한다.
- 오래 도는 고루틴에는 `context`로 끝낼 길과 `recover` 안전망을 둔다.
- 오류는 `fmt.Errorf("어디서: %w", err)`로 감싸고 `errors.Is`/`errors.As`로 구분한다.
- `.go`, `.proto`, `go.mod`, `go.sum`은 LF로 고정되어 있다(`.gitattributes`).

## 빌드와 테스트

```
go build ./... && go vet ./... && go test ./...
go run ./services/matchmaker/cmd/matchmaker -config services/matchmaker/config/matchmaker.yaml
buf lint && buf generate
```

- 기본 설정은 Kubernetes 없이 가짜 할당기(`127.0.0.1:7777`)로 뜬다. gRPC 9090, HTTP(`/healthz`, `/metrics`) 8081.
- Windows에는 cgo용 gcc가 없어서 `go test -race`는 CI(Linux)가 돌린다. 로컬에서 보려면 WSL에서 돌린다.
- CI는 proto를 고치고 `buf generate`를 잊으면 실패한다. proto를 바꿨으면 `gen/`도 함께 커밋한다.

## 현재 위치

진행할 때마다 이 목록을 갱신한다.

- M0 완료. C# v0는 `v0-csharp` 태그에만 남아 있다.
- M2 진행 중: proto 계약, Go 매치메이커, API 게이트웨이 완료. 개발용 인증(JWT)이 남았다.
- M1(UE 연동)은 엔진 소스 빌드 중.
- Open Match 2 도입 0, 1단계 완료: 대기열을 `Pool` 인터페이스로, 게임 모드 설정을 `GameModes`로, 매칭 규칙을 순수 함수 `FIFOMatch`로 분리했다. 다음 후보는 M2 게이트웨이, 또는 OM2 2단계(om-core 로컬 실행, Docker 필요). 단계는 로드맵의 "Open Match 2 도입" 절을 따른다.
- 하트비트 만료 추가: `GetTicket` 조회가 하트비트다. `idleTimeout`(기본 30s) 동안 조회가 없으면 대기 티켓을 `Expired`로 정리한다. 인증이 생기면 티켓 주인의 조회만 하트비트로 셀지 정한다.
- 할당 호출에 `allocationTimeout`(기본 10s)을 걸었다. 할당에 성공하지 못하면 이유(빈 서버 없음, 오류, 시간 초과)와 상관없이 대기열의 원래 자리로 돌려보내고 `noCapacityBackoff`만큼 쉰다. 실패가 계속되면 `queueTimeout`에 걸려 `EXPIRED`로 끝난다. 오류 횟수(`maxAllocationErrors`)는 없앴다. 일시적 오류 재시도는 M3의 할당기 재시도가 맡는다. proto의 `FAILED`는 남아 있지만 지금은 이 상태로 가는 경로가 없다.
- CI(GitHub Actions) 추가.
- API 게이트웨이 추가: 생성된 grpc-gateway 라우트, 요청 ID(`X-Request-Id` → 메타데이터 `x-request-id`) 전파, 요청별 시간 제한(504), `/docs`(Swagger UI), `/readyz`. 게이트웨이는 매치메이커 `internal`을 import할 수 없어서 생성된 gRPC 인터페이스로만 테스트한다. 다음 작업은 M2 개발용 인증.
