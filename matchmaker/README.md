# Matchmaker

UE5 Lyra 데디서버를 위한 매치메이커 API (ASP.NET Core, .NET 10).
플레이어 티켓을 모아 매치를 만들고, **Agones**에 게임 서버를 할당받은 뒤, 클라이언트에 접속 정보를 돌려준다.
**Quilkin** 모드에서는 게임 서버 IP 대신 프록시 주소와 플레이어별 라우팅 토큰을 준다.

## 흐름

```
Lyra 클라이언트                 Matchmaker                       Agones / Quilkin
     │ POST /v1/tickets              │                                  │
     │──────────────────────────────▶│ 큐에 추가 (Queued)               │
     │                               │                                  │
     │                               │ 매칭 루프 (500ms마다)            │
     │                               │  - MaxPlayers 모이면 즉시        │
     │                               │  - MinPlayers 이상 + MaxWait 경과 │
     │                               │                                  │
     │                               │ GameServerAllocation 생성 ──────▶│ Ready 서버 → Allocated
     │                               │  (라벨: match-id, game-mode       │
     │                               │   어노테이션: 플레이어 목록,      │
     │                               │   quilkin.dev/tokens)            │
     │ GET /v1/tickets/{id} (폴링)    │                                  │
     │──────────────────────────────▶│ Matched + assignment             │
     │◀──────────────────────────────│ {host, port, routingToken}       │
     │                                                                  │
     │ UDP (Direct: 게임 서버로 / Quilkin: 프록시로, 패킷 끝에 토큰) ─────▶│
```

## API

| 메서드 | 경로 | 설명 |
|---|---|---|
| `GET` | `/v1/gamemodes` | 설정된 게임 모드 목록 |
| `POST` | `/v1/tickets` | 티켓 생성. `{ "playerId": "...", "gameMode": "elimination" }` → `201`. 이미 활성 티켓이 있으면 `409`와 기존 티켓 ID |
| `GET` | `/v1/tickets/{id}` | 티켓 상태. `Matched`가 되면 `assignment`에 접속 정보 |
| `DELETE` | `/v1/tickets/{id}` | 취소. `Queued` 상태일 때만 가능 (`204`), 할당 중이거나 완료되었으면 `409` |
| `GET` | `/healthz` | 헬스 체크 |
| `GET` | `/metrics` | Prometheus 지표 |

티켓 상태: `Queued` → `Allocating` → `Matched` / `Failed`, 또는 `Cancelled`, `Expired`(큐 대기 시간 초과).

`Matched` 응답 예시 (Quilkin 모드):

```json
{
  "ticketId": "420f35c311274aeeb05315cba1e4b824",
  "playerId": "alice",
  "gameMode": "elimination",
  "status": "Matched",
  "assignment": {
    "matchId": "7a2719fa3a584ed2965c7a06f6ebdcb3",
    "host": "proxy.local",
    "port": 7777,
    "routingToken": "OY82HwPGbs1U4y+6i9+N2w=="
  }
}
```

## 설정

`src/Matchmaker.Api/appsettings.json` 기준. Kubernetes에서는 ConfigMap을 `/app/config/appsettings.json`으로 마운트해 덮어쓴다.

| 키 | 기본값 | 설명 |
|---|---|---|
| `Matchmaking:GameModes:{모드}:MinPlayers` / `MaxPlayers` | 2 / 8 | 매치 인원 |
| `Matchmaking:GameModes:{모드}:MaxWaitSeconds` | 20 | 이 시간이 지나면 MinPlayers 이상으로 매치 |
| `Matchmaking:GameModes:{모드}:FleetSelector` | `agones.dev/fleet: lyra-{모드}` | 할당할 GameServer의 matchLabels |
| `Matchmaking:QueueTimeoutSeconds` | 120 | 큐 대기 한도 |
| `Matchmaking:MaxAllocationAttempts` | 3 | 할당 오류 시 재시도 한도 |
| `Matchmaking:NoCapacityBackoffMs` | 2000 | Ready 서버가 없을 때 재시도 간격 |
| `Allocation:Mode` | `Fake` | `Fake`(쿠버네티스 없이 고정 주소) / `Agones` |
| `Allocation:Fake:Address` / `Port` / `Capacity` | 127.0.0.1 / 7777 / 무제한 | 로컬 Lyra 서버에 바로 붙일 때 사용 |
| `Routing:Mode` | `Direct` | `Direct`(게임 서버 IP 직접) / `Quilkin`(프록시 + 토큰) |
| `Routing:Quilkin:PublicHost` / `PublicPort` | - / 7777 | 클라이언트가 접속할 Quilkin 주소 |
| `Routing:Quilkin:TokenLengthBytes` | 16 | Quilkin Capture 필터의 suffix 크기와 같아야 함 |

## 실행

```powershell
dotnet run --project src/Matchmaker.Api
```

`src/Matchmaker.Api/Matchmaker.Api.http`로 VS / Rider / VS Code(REST Client)에서 바로 호출해 볼 수 있다.

Quilkin 모드를 로컬에서 시험하려면:

```powershell
dotnet run --project src/Matchmaker.Api -- --Routing:Mode=Quilkin --Routing:Quilkin:PublicHost=proxy.local
```

## 테스트

```powershell
dotnet test
```

- `MatchmakingEngineTests`: 매치 구성, 대기 시간, 용량 부족 시 순서 보존과 백오프, 재시도 한도, 만료, Direct/Quilkin 라우팅
- `TicketServiceTests`: 중복 티켓 방지, 취소, 취소와 할당의 경합
- `AgonesAllocatorTests`: GameServerAllocation 요청 본문과 응답 파싱
- `ApiTests`: 실제 HTTP 파이프라인으로 티켓 생성부터 매칭까지

시간은 `TimeProvider`로 주입해서 테스트가 실제로 기다리지 않는다.

## Kubernetes 배포 (minikube)

Agones가 설치되어 있고, `agones.dev/fleet` 라벨이 설정과 일치하는 Fleet이 있어야 한다.
매니페스트는 저장소 루트의 [deploy/k8s/matchmaker.yaml](../deploy/k8s/matchmaker.yaml)에 있다. 아래 명령은 저장소 루트에서 실행한다.

```powershell
minikube image build -t matchmaker:dev matchmaker
```
```powershell
kubectl apply -f deploy/k8s/matchmaker.yaml
```

- `http://<minikube ip>:30080`으로 접근한다.
- ServiceAccount에는 `gameserverallocations` 생성 권한만 준다.
- Lyra Fleet이 준비되기 전에는 Agones 예제의 `simple-game-server` Fleet으로 할당을 시험할 수 있다. 이때는 ConfigMap의 `FleetSelector`를 그 Fleet의 라벨로 바꾼다.

## 설계 메모

- **상태 전이의 원자성:** 티켓 상태는 `Try*` 메서드로만 바뀐다. 플레이어 취소와 매칭 엔진의 할당 시작이 동시에 일어나도 하나만 성공한다.
- **용량 부족 처리:** Ready 서버가 없으면 플레이어를 원래 순서대로 큐 맨 앞에 되돌리고, 해당 모드만 잠시 멈춘다. 그동안 FleetAutoscaler가 서버를 늘린다.
- **할당기·라우터 추상화:** `IGameServerAllocator`(Fake/Agones)와 `IConnectionRouter`(Direct/Quilkin)를 설정만으로 바꾼다. 로컬 개발, minikube, GKE에서 같은 코드를 쓴다.
- **Quilkin 토큰:** 플레이어마다 고유 토큰을 만들어 할당 시 GameServer의 `quilkin.dev/tokens` 어노테이션에 등록한다. Quilkin의 Agones 프로바이더가 이를 읽어 프록시에 라우팅 표를 배포한다. 어노테이션 키와 형식은 사용하는 Quilkin 버전의 문서로 확인할 것.

## 다음 단계

- [ ] 플레이어 인증 (현재는 `playerId`를 그대로 신뢰함)
- [ ] 수평 확장: 티켓과 큐를 Redis로 옮기고 매칭 루프는 리더 선출로 하나만 실행
- [ ] 폴링 대신 SSE/WebSocket으로 매칭 결과 푸시
- [ ] Agones Allocator Service(gRPC + mTLS)로 클러스터 밖에서 할당
- [ ] 스킬/지역 기반 매칭 규칙
