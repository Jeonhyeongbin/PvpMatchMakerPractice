# 아키텍처

## 전체 구성

```
[Lyra 클라이언트 (UE5)]
   │ ① HTTP: 티켓 생성 → 폴링 → {host, port, routingToken}
   ▼
[매치메이커 (ASP.NET Core)] ──② GameServerAllocation(+라벨, 어노테이션)──▶ [Agones]
   │                                                                    │
   │ ③ UDP: UE 넷코드 패킷 끝에 토큰을 붙여 전송                           ▼
[Quilkin 프록시] ──④ 토큰 제거 후 라우팅──▶ [Lyra 데디서버 Pod들 (Linux, Agones SDK)]

[Prometheus + Grafana] ◀── 매치메이커 / Agones / Quilkin 지표
```

## 구성 요소별 책임

| 구성 요소 | 위치 | 책임 |
|---|---|---|
| 매치메이커 | `matchmaker/` | 티켓 큐, 매치 구성, Agones 할당 요청, 플레이어별 라우팅 토큰 발급 |
| LyraMatchmaking | `unreal/Plugins/LyraMatchmaking` | 클라이언트에서 매치메이커 호출, 배정된 주소로 `ClientTravel`, 패킷에 토큰 추가 |
| LyraAgones | `unreal/Plugins/LyraAgones` | 서버 생명주기(Ready, Health, Shutdown), 매칭된 플레이어만 접속 허용 |
| Agones | 클러스터 | Fleet 관리, GameServer 할당, 자동 확장 |
| Quilkin | 클러스터 | 단일 UDP 진입점, 토큰으로 GameServer 선택, 서버 IP 은닉 |

## 매칭에서 접속까지

1. 클라이언트가 `POST /v1/tickets`로 티켓을 만들고 `GET /v1/tickets/{id}`를 폴링한다.
2. 매치메이커가 인원을 모으면 `GameServerAllocation`을 만든다.
   - selector: 모드별 Fleet 라벨 (`agones.dev/fleet: lyra-elimination`)
   - 라벨: `matchmaker/match-id`, `matchmaker/game-mode`
   - 어노테이션: `matchmaker/players`(허용 플레이어 목록), `quilkin.dev/tokens`(플레이어별 토큰)
3. Agones가 Ready 상태 GameServer 하나를 Allocated로 바꾸고 라벨과 어노테이션을 붙인다.
4. LyraAgones가 Allocated 이벤트에서 허용 플레이어 목록을 읽어 둔다.
5. Quilkin 관리 서버가 GameServer의 토큰 어노테이션을 보고, 토큰과 서버 주소의 매핑을 프록시에 배포한다.
6. 클라이언트는 `Matched` 응답을 받아 Quilkin 주소로 접속한다. 모든 패킷 끝에 자기 토큰을 붙인다.
7. Quilkin은 토큰을 떼어내고(Capture 필터) 해당 GameServer로 전달한다(TokenRouter 필터).
8. 서버는 `PreLogin`에서 허용 목록에 없는 플레이어를 거부한다.
9. 매치가 끝나면 서버가 `Shutdown()`을 호출하고, Fleet이 새 Ready 서버로 채운다.

## 라우팅 모드

| 모드 | 클라이언트가 받는 주소 | 용도 |
|---|---|---|
| Direct | GameServer 노드 IP와 hostPort | Quilkin 도입 전 단계, 디버깅 |
| Quilkin | Quilkin 프록시 주소와 토큰 | 최종 구성 |

매치메이커 설정 `Routing:Mode` 하나로 바꾼다. 클라이언트는 응답에 토큰이 있을 때만 패킷 핸들러를 켠다.

## 설계 결정

- **매치메이커는 단일 인스턴스:** 포트폴리오 범위에서는 인메모리 상태로 충분하다. 수평 확장 경로(Redis와 리더 선출)는 매치메이커 README에 정리했다.
- **Lyra 원본은 건드리지 않음:** 기능은 플러그인과 Game Feature로 추가하고, 불가피한 수정만 패치로 남긴다.
- **최소 권한:** 매치메이커 ServiceAccount는 `gameserverallocations` 생성 권한만 갖는다.
