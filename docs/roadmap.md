# 로드맵

지금 목표는 **M7(텔레메트리와 모니터링)까지**다. M8 이후(운영 자동화, 멀티 리전, 부하 테스트)는 아래 [목표 밖](#목표-밖-m7-이후) 절에 남겨 두고, M7까지 끝낸 뒤 다시 정한다.

## 목표 아키텍처

```
[UE 클라이언트] ─HTTP/JSON─▶ [API 게이트웨이 (Go)] ─gRPC─▶ [매치메이커 (Go)]
      │                       │  OpenAPI 문서                 ├─ Redis (티켓 상태), om-core (대기열·매칭)
      │                       │                               └─ Agones 할당 (GameServerAllocation)
      │                       └─gRPC─▶ [전적 서비스 (Go)] ── PostgreSQL
      │
      └─UDP + 토큰─▶ [Quilkin] ─▶ [Lyra 데디서버 Fleet] ── Agones
                                       │  매치 결과 보고 (같은 매치는 한 번만 저장)
                                       └─HTTP/JSON─▶ [전적 서비스]

[OpenTelemetry Collector] ─▶ Prometheus · Loki · Tempo ─▶ Grafana · Alertmanager
```

- 클라이언트와 데디서버는 HTTP/JSON만 쓴다. UE에 gRPC 라이브러리를 붙이지 않으려는 것이다. 클라이언트의 요청은 게이트웨이가 gRPC로 바꿔 주고, 데디서버의 매치 결과는 전적 서비스가 HTTP로 직접 받는다.
- 서비스끼리는 gRPC로 통신한다. 계약은 모두 `proto/`에 있고, 코드는 생성한다.
- 백엔드(게이트웨이, 서비스)는 모두 Go로 작성한다.

## 마일스톤

### M0. 매치메이커 v0 ✅

설계를 검증하려고 C#(.NET 10)으로 만든 첫 버전. 티켓 큐, 매칭 엔진, Agones 할당, Direct/Quilkin 라우팅, Prometheus 지표.
M2에서 Go로 옮긴 뒤 저장소에서 지웠고, 코드는 `v0-csharp` 태그에 남아 있다.

### M1. UE 연동 기초 ✅

| 작업 | 완료 기준 |
|---|---|
| A. Windows 에디터 서버로 접속 ✅ | 클라이언트가 `open 127.0.0.1:7777`로 접속, 두 플러그인 로그 확인 |
| B. 클라이언트 매칭 플러그인 ✅ | 메인 메뉴에서 아이디를 넣고 버튼(또는 콘솔 명령 `Matchmake elimination <아이디>`)으로 티켓 생성, 폴링, 자동 접속, 취소. 규칙은 [클라이언트 연동 흐름](../services/matchmaker/README.md#클라이언트-연동-흐름)을 따른다 |
| C-1. 데디서버의 Ready, Health ✅ | Agones 공식 UE 플러그인 사용. 로컬 SDK 서버로, 맵 로드가 끝난 뒤 Ready를 한 번 보내고 Health를 계속 보내는 것 확인 |
| A-Linux. Linux 서버 패키징과 Docker 실행 ✅ | 컨테이너 서버에 Windows 클라이언트 접속, Ready·Health, `SIGTERM`에 정상 종료. 방법은 [이미지 문서](../docker/lyra-server/README.md) |
| minikube에서 접속 ✅ | 클라이언트의 매칭 버튼 → 게이트웨이 → 매치메이커 → Agones가 할당한 Lyra 서버에 접속. 클라이언트 두 개가 같은 서버에 들어가는 것 확인. 방법은 [배포 문서](../deploy/README.md) |
| C-2. 할당 감지와 플레이어 명단 ✅ | 할당되면 서버가 알림을 받아 `matchmaker/players` 명단을 읽는 것을 minikube에서 확인 |
| C-3. 플레이어 확인 ✅ | 명단에 없는 플레이어와 할당되기 전의 접속을 서버가 거부하는 것을 minikube에서 확인 |
| C-4. Shutdown ✅ | 매치가 끝나거나 60초 동안 아무도 없으면 서버가 스스로 종료하고 Fleet이 새 서버로 채우는 것을 minikube에서 확인. 할당 뒤 아무도 접속하지 않은 서버도 정리된다 (매치메이커가 할당 시간 초과로 포기한 서버가 남지 않게) |
| C-5. 전체 확인 ✅ | [배포 문서](../deploy/README.md)대로 다시 올려, 매칭 → 접속 → 매치 종료(콘솔 명령 `Cheat PlayNextGame`) → 서버 교체 → 같은 클라이언트로 다시 매칭까지 한 번에 확인. 한 명만 나가면 서버가 남고, 모두 나가면 종료하는 것도 확인 |
| C-6. 매치를 처음부터 시작 ✅ | 빈 서버에서도 Lyra의 매치 시계가 돌아, 곧 끝날 매치에 할당될 수 있었다. 할당되면 맵을 다시 열어 매치를 처음부터 시작한다 |

Agones는 Ready를 보낸 서버만 할당하므로 C-1을 먼저 했다. 실제 Agones에서 접속하는 것을 앞당기려고 C-2 이후는 Linux 이미지 다음에 한다.

### M2. API 계층: Protobuf 계약, gRPC, 게이트웨이

| 작업 | 완료 기준 |
|---|---|
| `proto/` 계약 정의 | `matchmaking.v1`, `record.v1`(M4). `buf lint`, `buf breaking`을 CI에서 실행 |
| 매치메이커를 Go gRPC 서비스로 재작성 | `grpc-go`로 구현. 티켓 상태 전이, 큐 규칙, 할당 실패 처리는 v0 설계를 그대로 옮기고, 테스트 32개를 테이블 테스트로 이전. Agones 할당은 `client-go`. 헬스 체크는 gRPC Health Checking Protocol |
| Go API 게이트웨이 | `grpc-gateway`로 HTTP/JSON 라우트 생성, OpenAPI 문서와 Swagger UI 제공, 요청 ID 전파 ✅. 플레이어 JWT 검증은 개발용 인증과 함께 |
| 개발용 인증 | 게이트웨이가 검증할 플레이어 토큰 발급(개발용 로그인). 매칭 API는 토큰의 플레이어 ID만 신뢰. 티켓 ID는 om-core가 만든 값(밀리초 시각-순번)이라 짐작할 수 있으므로, `GetTicket`·`CancelTicket`은 티켓 주인만 부를 수 있게 막는다 |
| UE 클라이언트 전환 ✅ | 매칭 플러그인이 게이트웨이의 HTTP/JSON API를 호출 |

저장소 루트에 Go 모듈 하나를 두고 `services/`, `gateway/`, `proto/`로 나눈다. (계약, Go 매치메이커, `gateway/`는 완료, C# `matchmaker/`는 제거)

### M3. 분산 시스템 신뢰성

| 작업 | 완료 기준 |
|---|---|
| 티켓·큐를 Redis로 이전 (`go-redis`, Lua 스크립트로 원자적 상태 전이) ✅ | 일관성. 여러 인스턴스가 같은 티켓을 동시에 바꿔도 하나만 성공 |
| 티켓 생성에 멱등 키 (`request_id`), 매치마다 할당 기록 | 멱등성. 클라이언트 재시도나 매치메이커 재시작으로 같은 매치를 두 번 할당하지 않음 |
| Agones 호출에 시간 제한(`allocationTimeout`), 실패하면 대기열로 돌려보내고 잠시 쉼(`noCapacityBackoff`) ✅ | 장애 격리. Agones API 장애가 매치메이커 전체를 멈추지 않음 |
| 장애 테스트 | 매치메이커·om-core·Redis 재시작, Agones 오류 주입 상황의 동작을 테스트와 문서로 남김 |

티켓 상태는 Redis로 옮겼다(`Store`, `deploy/chart/templates/redis.yaml`). 그 뒤 대기열과 매칭 호출은 Open Match 2(om-core, `deploy/chart/templates/om-core.yaml`)로 넘겼고, 티켓 상태·접속 정보·플레이어당 티켓 하나는 Redis `Store`에 남았다. 멱등 키는 아직 남았다.

할당기 안의 재시도와 회로 차단기는 만들지 않기로 했다. 할당에 실패한 플레이어는 대기열의 원래 자리로 돌아가 `noCapacityBackoff`(2초) 뒤 다시 매칭되고, `Retry-After`가 붙은 429·5xx 응답은 Kubernetes 클라이언트(`client-go`)가 스스로 다시 보낸다. 따로 만들어도 몇 초를 아끼는 정도라 구조를 단순하게 둔다.

매치메이커는 한 대(replicas 1)로 둔다. 여러 대로 늘리려고 계획했던 리더 선출(Kubernetes Lease)은 하지 않기로 했다. OM2는 디렉터 여럿이 동시에 도는 것을 허용하고(아래 "Open Match 2 도입"), 같은 티켓을 두 번 할당하는 것은 Redis `Store`의 `Queued → Allocating` 전이가 막는다. 한 대로 두면 매치가 쪼개질 일도 없다.

### Open Match 2 도입 (단계적)

[Open Match 2](https://github.com/googleforgames/open-match2)는 티켓 보관과 매칭 호출을 맡는 `om-core`와, 매치를 실제로 만드는 MMF(Matchmaking Function), 그리고 매치를 받아 게임 서버를 할당하는 디렉터로 나뉜다. 옮기기 전 매치메이커의 대기열(Redis `Store`의 대기열 색인), `FIFOMatch`(매칭 규칙), `Engine`(할당)이 각각 이 세 역할에 대응해서, 인터페이스 경계를 하나씩 바꿔 끼우는 방식으로 옮겼다. 단계마다 기존 테스트가 그대로 통과하는지 확인했다.

3단계까지 마쳐서 지금은 om-core가 대기열을, 매치메이커 안의 MMF 서버(`openmatch.MMF`)가 `FIFOMatch`로 매칭 규칙을, 엔진이 디렉터로서 매치 요청과 할당을 맡는다. 티켓 상태와 접속 정보는 Redis `Store`에 남았다.

공식 저장소와, om-core를 직접 띄워(2·3단계) 확인한 OM2의 동작:

- 티켓은 `CreateTicket` 직후 비활성 상태라 매칭 대상이 아니다. `ActivateTickets`로 활성화해야 풀에 들어간다. 정해진 TTL이 지나면 만료된다.
- 디렉터가 `InvokeMatchmakingFunctions`에 Profile(이름 붙은 Pool 묶음)을 보내면, om-core가 필터(태그, 문자열 일치, 숫자 범위, 생성 시각 범위)로 Pool마다 티켓을 채워 MMF에 넘기고, MMF가 돌려준 매치를 스트림으로 돌려준다.
- 매치에 들어간 티켓은 om-core가 자동으로 비활성화한다. 할당에 실패하면 디렉터가 다시 활성화해야 한다.
- 대기 티켓 목록을 읽는 API가 없다. 풀의 티켓은 MMF 안에서만 보이므로, om-core를 쓰려면 매칭 규칙을 MMF로 옮겨야 한다. 그래서 "대기열만 om-core로" 바꾸는 단계는 따로 둘 수 없고, 매치메이커 연결은 MMF 분리와 함께 한다.
- 활성화·비활성화는 요청이 바로 돌아오지만 om-core 캐시에 반영되기까지 시간이 걸린다(로컬 memory 모드에서 수 초 안). 취소 직후의 매칭 요청에 그 티켓이 나올 수 있으므로, 매치 결과는 Redis `Store`의 상태 전이로 한 번 더 거른다.
- 티켓 ID는 om-core가 만든다. 티켓 수명은 최대 `OM_CACHE_TICKET_TTL_MS`(기본 600초)다.
- 게임 서버 할당은 OM2가 하지 않는다. 할당 결과 전달용 `WatchAssignments`는 폐기 예정이라, 접속 정보는 지금처럼 매치메이커의 `GetTicket`으로 돌려준다.
- 동시에 여러 MMF 호출이 같은 티켓을 고르는 것을 막아 주지 않는다. 공식 문서(`docs/ADVANCED.md`, `docs/MIGRATION.md`)는 이것을 의도된 설계로 보고, 겹친 티켓을 가려내고 버린 매치의 티켓을 다시 켜는 일을 디렉터에 맡긴다(OM1의 synchronizer와 evaluator는 없앴다). 디렉터를 한 곳에서만 돌리라는 요구는 없다. 이 매치메이커에서는 Redis `Store`의 `Queued → Allocating` 전이가 그 확인이라, 매치메이커 Pod가 여럿이어도 같은 티켓을 두 번 할당하지 않는다. 그래서 리더 선출은 하지 않고, 매치가 쪼개지지 않도록 매치메이커를 한 대로 둔다.
- 기본값(`OM_MATCH_TICKET_DEACTIVATION_WAIT=true`)에서 om-core는 매치에 든 티켓을 끈 것을 확인한 뒤 매치를 돌려준다. 그래서 겹침은 매칭 요청 둘이 동시에 진행될 때(om-core가 여러 대면 복제가 늦을 때도) 생긴다.
- 아직 공개 프리뷰 단계라 API가 바뀔 수 있다. 마지막 태그(`v2.0.2`)가 2024-07이라 확인은 `main` 커밋(2026-11-19, `31bee6d`) 기준으로 했다. 이 커밋은 Go 1.26.10을 요구한다.
- om-core는 Go 프로그램 하나라 소스에서 빌드해 `OM_STATE_STORAGE_TYPE=memory`로 띄우면 Redis와 Docker 없이 돈다(gRPC 50581). om-core가 부를 MMF 주소에는 스킴(`http://`)이 있어야 한다.
- 공식 이미지는 버전 태그 없이 최신판만 있다. 그래서 배포용 이미지는 `go.mod`에 고정한 버전을 소스에서 빌드한다(`deploy/om-core/Dockerfile`). cgo를 쓰지 않고 설정은 환경 변수로만 읽어서 셸 없는 이미지에서 읽기 전용 파일 시스템으로 돌릴 수 있다.
- gRPC 헬스 체크 API가 없어서 Kubernetes에서는 gRPC 포트(50581)에 TCP로 붙는지로 준비 상태를 본다. memory 모드는 인스턴스끼리 상태를 나누지 않아서 한 대만 띄우고, 업데이트할 때도 두 대가 겹치지 않게 Recreate로 바꾼다.

| 단계 | 작업 | 완료 기준 |
|---|---|---|
| 0. 경계 분리 ✅ | 대기열을 `Pool` 인터페이스(`MemoryPool`)로, 게임 모드 설정을 `GameModes`로 분리. `Pool`은 이후 Redis 이전에서 없애고 대기열은 `Store`가 상태의 색인으로 함께 관리했다가, 3단계에서 om-core로 넘김 | Engine·Service가 정해진 경계로만 대기열을 씀. 기존 테스트 통과 |
| 1. 매칭 규칙 분리 ✅ | 매치 판단(최대 인원, 최소 인원과 최대 대기)을 "대기 티켓 목록 → 매치 목록" 모양의 순수 함수 `FIFOMatch`(`MatchFunc` 타입)로 분리. 엔진은 대기 티켓을 읽기만 하고, 꺼내기와 되돌리기는 상태 전이로 처리 | 규칙 함수를 테이블 테스트로 단독 검증 |
| 2. om-core 로컬 실행과 동작 확인 ✅ | om-core를 소스에서 빌드해 memory 모드로 띄우고, 디렉터와 MMF를 함께 둔 일회용 실험 프로그램으로 생성·활성화·매칭 요청·자동 비활성화·재활성화·모드별 Pool 필터·비활성화를 차례로 확인. 저장소 코드는 바꾸지 않음 | 확인한 동작을 위 목록에 기록 |
| 3. MMF 분리와 매치메이커 연결 ✅ | `FIFOMatch`를 감싼 gRPC MMF 서버를 두고, 엔진이 디렉터로서 `InvokeMatchmakingFunctions` 호출. `CreateTicket` 때 om-core에 티켓을 먼저 만들고 그 ID를 매치메이커 티켓 ID로 그대로 써서 Redis `Store`에 저장한 뒤 활성화, 할당 실패 시 재활성화, 취소 시 비활성화. Redis 대기열은 없앰: 조회가 끊긴 티켓은 매치에서 꺼낼 때, 대기 시간이 지난 티켓은 읽을 때 만료하고, 대기 인원 지표는 MMF가 기록. 배포 매니페스트에 om-core 추가. 티켓 상태와 접속 정보는 Redis `Store`에 그대로 | 실제 om-core 위에서 생성, 매칭, 취소, 할당 실패 뒤 다시 매칭, 만료 시나리오 통과(`integration` 태그로 분리). 단위 테스트는 om-core 없이 `FakeQueue`로. minikube에 Redis·om-core·매치메이커와 Agones(테스트 게임 서버 Fleet)를 올려 생성 → 매칭 → 할당 → `MATCHED` 확인 |

4단계(리더 선출과 결합, 직접 구현과 OM2를 비교하는 ADR)는 하지 않기로 했다. 리더 선출이 필요 없는 이유는 M3 절에, 비교한 내용은 이 절의 목록에 있다.

### M4. 전적 서비스와 DB

매치가 끝나거나 모두 나가면 Lyra 서버가 결과를 한 번 보내고, 전적 서비스가 PostgreSQL에 저장한다.

| 작업 | 완료 기준 |
|---|---|
| 1. 결과 저장과 전적 조회 (Go, PostgreSQL) ✅ | 테이블은 매치와 매치별 플레이어 결과 2개. 같은 매치가 여러 번 와도 한 번만 저장. 실제 PostgreSQL로 테스트 |
| 2. gRPC 계약과 게이트웨이 연결 ✅ | `/docs`에서 전적 조회를 불러 볼 수 있음. 실행 방법은 [서비스 문서](../services/record/README.md) |
| 3. 데디서버의 결과 보고 ✅ | 매치가 끝나면 플레이어별 처치·죽음·승패를 전적 서비스로 바로 보내고, 그 뒤에 종료. 봇과 한 판을 끝까지 진행해 서버의 점수와 저장된 값이 같은 것을 Windows에서 확인 |
| 4. 배포와 전체 확인 ✅ | Helm 차트에 PostgreSQL과 전적 서비스 추가. minikube에서 매칭 → 접속 → 매치 종료 → 저장 → 전적 조회까지, 두 매치의 전적이 더해지는 것과 전적 서비스와 DB를 다시 띄워도 남는 것을 확인 |
| 5. 중간에 나간 플레이어와 피해량 기록 ✅ | 중간에 나간 플레이어는 패배로 남고, 모두 나가도 매치가 저장됨. 준 피해와 받은 피해도 전적에 나옴. minikube에서 두 명이 총으로 겨뤄, 한 명이 나간 판과 모두 나간 판의 전적을 게이트웨이로 확인 |

매치메이커가 할당할 때 미리 기록하는 것과 매치 시작 보고는 하지 않는다. Lyra 서버가 매치 ID와 플레이어 명단을 할당 때 이미 받으므로 끝날 때 한 번에 보내면 된다. 서비스 간 호출이 없으니 실패했을 때 되돌리는 처리도 필요 없다.

### M5. Kubernetes 배포와 스케일링 ✅

| 작업 | 완료 기준 |
|---|---|
| Lyra Fleet과 서비스 Helm 차트 ✅ | `helm install` 한 번으로 minikube에 설치하고 매칭까지 확인. 환경마다 달라지는 값은 `values.yaml`에 모았다. 다른 환경용 값 파일은 그 환경에 올릴 때 만든다 |
| FleetAutoscaler (Buffer 정책) ✅ | 빈 서버를 2대 남기고 전체는 5대까지. 세 매치를 잇달아 요청하면 서버가 늘어 세 번째 매치도 할당되고, 서버들이 종료하면 2대로 줄어드는 것을 minikube에서 확인 |
| 서버 생명주기 검증 ✅ | 매치 종료 후 Shutdown, Fleet이 Ready 서버를 다시 채우는 과정 확인. M1의 C-4, C-5에서 했다 |

대기열 길이로 서버 수를 계산하는 웹훅 오토스케일러(Go)는 만들지 않기로 했다. Buffer 정책만으로 서버가 자동으로 늘고 준다. 웹훅은 사람이 몰릴 때 서버를 나누지 않고 한 번에 늘려 줄 뿐이고, 최대 5대인 환경에서는 차이가 작다.

Lyra Fleet 매니페스트(`deploy/chart/templates/lyra-fleet.yaml`)는 M1에서 만들었다. 매치메이커의 실제 할당(`Allocated`)은 Lyra 서버로, 빈 서버가 없을 때(`UnAllocated`)는 Agones의 테스트 게임 서버(`simple-game-server`)로 minikube에서 확인했다.

### M6. Quilkin

| 작업 | 완료 기준 |
|---|---|
| 1. 매치마다 토큰 하나 ✅ | Quilkin 2026.12.0은 게임 서버마다 토큰을 하나만 읽는다. 매치메이커가 매치마다 토큰을 하나 만들어 어노테이션에 등록하고, 매치의 플레이어가 함께 쓴다 |
| 2. Quilkin 배포 ✅ | Helm 차트에 추가. 할당된 게임 서버의 토큰을 Quilkin이 읽고, 토큰을 붙인 패킷이 그 서버로 가는 것을 minikube에서 확인(토큰이 없거나 틀린 패킷은 버린다) |
| 3. UE 클라이언트의 토큰 붙이기 ✅ | Quilkin 공식 UE 플러그인 사용. 클라이언트가 보내는 모든 패킷 끝에 토큰을 붙여, Quilkin 주소로 minikube의 Lyra 서버에 접속되는 것 확인(매칭 결과는 가짜 게이트웨이로 줌) |
| 4. 전체 확인 ✅ | `routing.mode`를 `quilkin`으로 바꾸고, 클라이언트 두 개가 프록시 주소만으로 접속해 매치를 제한 시간까지 진행하고 전적이 저장되는 것 확인 |

### M7. 텔레메트리와 모니터링

| 작업 | 완료 기준 |
|---|---|
| OpenTelemetry 계측 (Go) | 게이트웨이 → 매치메이커 → Agones 할당까지 트레이스 하나로 이어짐 |
| 수집 파이프라인 | OTel Collector → Prometheus(지표), Loki(로그), Tempo(트레이스). 데디서버 로그도 Loki로 |
| 대시보드 | 대기열 크기, 매칭까지 걸린 시간, 할당 지연·실패율, Fleet 상태 |
| 알림 규칙 | 할당 실패율 상승, Ready 서버 고갈, 매칭 지연 증가 |

### 목표 밖 (M7 이후)

처음 계획의 M8~M10이다. M7까지 끝낸 뒤 필요하면 다시 정한다.

| 묶음 | 내용 |
|---|---|
| 운영 자동화와 관리자 툴 | 이미지 빌드와 레지스트리 푸시, Helm lint(테스트, `buf` 검사, 생성 코드 확인을 하는 CI는 이미 있다). 관리자 API와 웹(Go 템플릿 + htmx). Terraform으로 GKE 클러스터. 로컬 환경 스크립트 |
| 멀티 리전 | 클러스터 두 개, 리전 인지 매칭, Agones Allocator Service(gRPC, mTLS)로 리전 간 할당, 리전 장애 격리 |
| 부하 테스트와 마무리 | Go 부하 생성기(가상 플레이어 수천 명), 시연 영상, UE 없이 돌아가는 데모 |
