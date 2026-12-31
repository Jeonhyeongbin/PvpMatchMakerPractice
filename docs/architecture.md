# 아키텍처

## 전체 구성

```mermaid
flowchart TB
  C["Lyra 클라이언트 (UE5)<br/>LyraMatchmaking"]
  GW["API 게이트웨이 (Go)"]
  MM["매치메이커 (Go)"]
  RS["전적 서비스 (Go)"]
  PG[("PostgreSQL<br/>매치 결과")]
  R[("Redis<br/>티켓 상태")]
  OM["om-core (Open Match 2)<br/>매칭 대기열"]
  AG["Agones<br/>Fleet · GameServer"]
  QC["Quilkin 컨트롤 플레인"]
  Q["Quilkin 프록시"]
  DS["Lyra 데디서버 Pod들<br/>LyraAgones"]
  P["Prometheus + Grafana"]

  C -->|"① HTTP/JSON: 티켓 생성 · 폴링"| GW
  GW -->|gRPC| MM
  GW -->|gRPC| RS
  RS --> PG
  DS -->|"⑤ HTTP/JSON: 매치 결과"| RS
  MM -->|"티켓 상태 (Lua)"| R
  MM -->|"gRPC: 티켓 등록 · 매치 요청"| OM
  OM -->|"gRPC: MMF 호출"| MM
  MM -->|"② GameServerAllocation<br/>라벨 · 어노테이션"| AG
  AG -->|"Ready → Allocated"| DS
  AG -.->|"토큰 어노테이션"| QC
  QC -.->|"xDS: 토큰 → 서버 주소"| Q
  C ==>|"③ UDP 게임 패킷 + 토큰"| Q
  Q ==>|"④ 토큰 떼고 전달"| DS
  MM & OM & AG & QC & Q -.->|지표| P
```

- ①: 클라이언트는 티켓을 만든 뒤 폴링하다가 `MATCHED`가 되면 접속 정보(`host`, `port`, `routingToken`)를 받는다.
- 매치메이커는 티켓 상태(상태, 접속 정보, 마지막 조회 시각)를 Redis에 두고, 매칭 대기열은 om-core에 둔다. 매칭 루프가 om-core에 매치를 요청하면, om-core가 대기 티켓을 모아 매치메이커의 MMF 서버(`FIFOMatch`)를 불러 매치를 받아 온다.
- ③④: 게임 패킷은 매치메이커를 거치지 않는다. 클라이언트가 Quilkin으로 보내고, Quilkin이 토큰을 보고 해당 데디서버로 넘긴다.
- ⑤: 매치가 끝나거나 모두 나가면 데디서버가 플레이어별 결과를 전적 서비스로 바로 보내고, 전적 서비스가 PostgreSQL에 저장한다. 게이트웨이는 클라이언트가 쓰는 곳이라 결과를 저장하는 주소를 두지 않는다. 클라이언트는 전적 조회만 할 수 있다.
- 점선은 데이터 경로가 아닌 설정·관측 경로다. Quilkin 컨트롤 플레인이 Agones의 GameServer 어노테이션에서 토큰과 서버 주소를 읽어 프록시에 알려 준다. 컨트롤 플레인이 내려가도 프록시는 이미 받은 목록으로 패킷을 계속 넘기고, 그동안 새로 할당된 서버만 컨트롤 플레인이 다시 뜬 뒤에 알게 된다.

매치메이커의 폴더 구성은 [매치메이커 README](../services/matchmaker/README.md#구조)에 있고, 내부 구조와 요청 흐름은 [matchmaker-architecture.html](matchmaker-architecture.html)에 그림과 함께 자세히 있다(내려받아 브라우저로 연다).

## 구성 요소별 책임

| 구성 요소 | 위치 | 책임 |
|---|---|---|
| API 게이트웨이 | `gateway/` | 클라이언트의 HTTP/JSON 요청을 gRPC로 변환, 요청 ID 전파, OpenAPI 문서와 Swagger UI. 인증은 M2 다음 작업 |
| 매치메이커 | `services/matchmaker/` | 티켓 상태 관리, om-core에 티켓 등록과 매치 요청(디렉터), 매칭 규칙(MMF 서버), Agones 할당 요청, 매치별 라우팅 토큰 발급. API 계약은 `proto/matchmaking/v1` |
| 전적 서비스 | `services/record/` | 데디서버가 보낸 매치 결과를 PostgreSQL에 저장(같은 매치는 한 번만), 플레이어 전적 조회. API 계약은 `proto/record/v1` |
| Redis | `deploy/chart/templates/redis.yaml` | 티켓 상태(`mm:ticket:{id}`)와 플레이어별 진행 중 티켓(`mm:player:{playerId}`). 상태 전이는 Lua 스크립트로 원자적으로 |
| om-core (Open Match 2) | `deploy/chart/templates/om-core.yaml` | 매칭 대기열. 켜진 티켓을 게임 모드별로 모아 MMF에 넘기고, 매치에 든 티켓은 끈다. 대기 시간이 지난 티켓은 지운다 |
| LyraMatchmaking | `unreal/Plugins/LyraMatchmaking` | 클라이언트에서 매치메이커 호출, 배정된 주소로 `ClientTravel`, 패킷에 토큰 추가 |
| LyraAgones | `unreal/Plugins/LyraAgones` | 서버 생명주기(Ready, Health, Shutdown), 매칭된 플레이어만 접속 허용, 매치 결과 전송 |
| Agones | 클러스터 | Fleet 관리, GameServer 할당, 자동 확장 |
| Quilkin | `deploy/chart/templates/quilkin.yaml` | 단일 UDP 진입점, 토큰으로 GameServer 선택, 서버 IP 은닉 |

## 매칭에서 접속까지

1. 클라이언트가 게이트웨이의 `POST /v1/tickets`로 티켓을 만들고 `GET /v1/tickets/{id}`를 폴링한다. 게이트웨이는 이를 매치메이커 gRPC(`CreateTicket`, `GetTicket`)로 바꿔 호출한다. 매치메이커는 티켓을 om-core에 만들고 Redis에 저장한 뒤 om-core에서 켠다.
2. 매칭 루프가 0.5초마다 om-core에 매치를 요청한다. om-core는 켜진 티켓을 매치메이커의 MMF 서버로 보내 매치를 받아 돌려준다. 매치가 나오면 매치메이커가 `GameServerAllocation`을 만든다.
   - selector: 모드별 Fleet 라벨 (`agones.dev/fleet: lyra-elimination`)
   - 라벨: `matchmaker/match-id`, `matchmaker/game-mode`
   - 어노테이션: `matchmaker/players`(허용 플레이어 목록), `quilkin.dev/tokens`(매치의 토큰 하나. 플레이어가 함께 쓴다)
3. Agones가 Ready 상태 GameServer 하나를 Allocated로 바꾸고 라벨과 어노테이션을 붙인다.
4. LyraAgones가 Allocated 이벤트에서 허용 플레이어 목록을 읽어 두고, 맵을 다시 열어 매치를 처음부터 시작한다.
5. Quilkin 컨트롤 플레인(`quilkin-control-plane`)이 할당된 GameServer의 토큰 어노테이션을 보고, 토큰과 서버 주소의 매핑을 프록시(`quilkin-proxy`)에 알려 준다.
6. 클라이언트는 `MATCHED` 응답을 받아 Quilkin 주소로 접속한다. 모든 패킷 끝에 받은 토큰을 붙인다.
7. Quilkin은 토큰을 떼어내고(Capture 필터) 해당 GameServer로 전달한다(TokenRouter 필터).
8. 서버는 `PreLogin`에서 허용 목록에 없는 플레이어를 거부한다. 클라이언트가 매칭할 때와 접속할 때 같은 플레이어 ID(메인 메뉴에 입력한 아이디)를 보낸다.
9. 매치가 끝나거나 60초 동안 아무도 없으면 서버가 플레이어별 처치, 죽음, 피해량, 승패를 전적 서비스의 `POST /v1/matches`로 보낸다. 도중에 나간 플레이어는 패배다.
10. 결과를 보낸 뒤 서버가 `Shutdown()`을 호출하고, Fleet이 새 Ready 서버로 채운다. 서버 수는 FleetAutoscaler가 빈 서버 2대가 남도록 조절한다.

## 라우팅 모드

| 모드 | 클라이언트가 받는 주소 | 용도 |
|---|---|---|
| Direct | GameServer 노드 IP(설정한 `publicHost`가 있으면 그 주소)와 hostPort | Kubernetes 없이 로컬에서 실행할 때, 디버깅 |
| Quilkin | Quilkin 프록시 주소와 토큰 | 배포(Helm 차트) |

매치메이커 설정 `routing.mode` 하나로 바꾼다. 클라이언트는 응답에 토큰이 있을 때만 Quilkin 플러그인을 켠다.

## 설계 결정

- **대기열은 Open Match 2(om-core)에:** 대기열은 om-core가 맡고, 매칭 규칙은 매치메이커 안의 MMF 서버에 둔다. om-core에는 대기 티켓을 읽는 API가 없어서, 만료는 티켓을 만질 때(매치에서 꺼낼 때, 조회할 때) 검사한다. 옮긴 과정은 [로드맵](roadmap.md)의 "Open Match 2 도입".
- **매치메이커는 한 대:** 티켓 상태는 Redis에 있어 재시작해도 남는다. Pod를 여럿 띄우면 매칭 루프도 여럿 돌아 om-core에 매치를 따로 요청한다. 같은 티켓을 두 번 할당하지는 않지만(Redis 전이가 가린다), 요청이 동시에 진행되면 매치가 깨지거나 작은 매치 둘로 나뉠 수 있어 replicas를 1로 둔다. 리더 선출로 여러 대를 돌리는 것은 하지 않기로 했다(이유는 [로드맵](roadmap.md)의 M3).
- **Lyra 원본은 건드리지 않음:** 기능은 플러그인과 Game Feature로 추가하고, 불가피한 수정만 패치로 남긴다.
- **최소 권한:** 매치메이커 ServiceAccount는 `gameserverallocations` 생성 권한만 갖는다.
