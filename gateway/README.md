# API 게이트웨이 (Go)

클라이언트(UE)의 HTTP/JSON 요청을 받아 매치메이커와 전적 서비스의 gRPC로 넘긴다. UE에 gRPC 라이브러리를 붙이지 않아도 되게 하려고 둔다.

```
[UE 클라이언트] ─HTTP/JSON─▶ [게이트웨이 :8080] ─gRPC─▶ [매치메이커 :9090]
                                               └─gRPC─▶ [전적 서비스 :9091]
```

데디서버는 게이트웨이를 쓰지 않는다. 매치 결과는 [전적 서비스](../services/record/README.md)로 바로 보낸다.

- 라우트는 직접 짜지 않는다. [matchmaking.proto](../proto/matchmaking/v1/matchmaking.proto)와 [record.proto](../proto/record/v1/record.proto)의 `google.api.http` 주석에서 `buf generate`가 만든 코드(`gen/go/**/*.pb.gw.go`)를 연결한다. `option (google.api.http)`를 붙인 RPC만 밖에서 부를 수 있다. 매치 결과 저장(`SaveMatch`)에는 일부러 붙이지 않았다.
- gRPC 오류 코드는 HTTP 상태로 바뀐다. 표는 [매치메이커 README의 오류 규칙](../services/matchmaker/README.md#오류-규칙)을 따른다.

## 실행

매치메이커를 먼저 띄운 뒤 실행한다. [전적 서비스](../services/record/README.md#실행)는 없어도 되고, 없으면 전적 API만 `503`이 된다.

```powershell
go run ./services/matchmaker/cmd/matchmaker -config services/matchmaker/config/matchmaker.yaml
```
```powershell
go run ./gateway/cmd/gateway
```

| 플래그 | 환경 변수 | 기본값 | 설명 |
|---|---|---|---|
| `-addr` | `GATEWAY_ADDR` | `:8080` | HTTP 주소 |
| `-matchmaker` | `MATCHMAKER_ADDR` | `127.0.0.1:9090` | 매치메이커 gRPC 주소 |
| `-record` | `RECORD_ADDR` | `127.0.0.1:9091` | 전적 서비스 gRPC 주소 |
| `-request-timeout` | | `5s` | gRPC 호출 한 번을 기다리는 최대 시간. 넘으면 `504` |

## Kubernetes에 올리기

매니페스트는 [deploy/chart/templates/gateway.yaml](../deploy/chart/templates/gateway.yaml)이다. 올리는 순서는 [배포 문서](../deploy/README.md#minikube에-올리기)를 따른다. 아직 인증이 없어서 클러스터 밖으로 열지 않는다(ClusterIP). PC의 클라이언트는 `port-forward`로 연결한다. 그러면 클라이언트 설정의 기본 주소(`http://127.0.0.1:8080`)를 그대로 쓴다.

```powershell
kubectl port-forward svc/gateway 8080:8080
```

매치메이커가 내려가면 게이트웨이 Pod는 다시 시작하지 않고 `/readyz`가 `503`이 되어 트래픽만 받지 않는다. 매치메이커가 돌아오면 스스로 복귀한다.

## 경로

| 경로 | 설명 |
|---|---|
| `GET /v1/gamemodes` | 게임 모드 목록 |
| `POST /v1/tickets` | 대기열 참가. 본문 `{"playerId":"p1","gameMode":"elimination"}` |
| `GET /v1/tickets/{ticketId}` | 티켓 조회. 이 조회가 하트비트다 |
| `DELETE /v1/tickets/{ticketId}` | 취소 (멱등) |
| `GET /v1/players/{playerId}/stats` | 플레이어 전적 조회 |
| `GET /docs` | Swagger UI. 브라우저에서 바로 요청을 보내 볼 수 있다 |
| `GET /openapi.json` | proto에서 생성한 OpenAPI 문서 |
| `GET /healthz` | 게이트웨이 프로세스가 살아 있으면 `200` (livenessProbe용) |
| `GET /readyz` | 매치메이커의 gRPC 헬스 체크까지 통과하면 `200`, 아니면 `503` (readinessProbe용). 전적 서비스는 보지 않는다. 없어도 매칭은 되기 때문이다 |

호출 순서와 오류 처리 규칙은 [클라이언트 연동 흐름](../services/matchmaker/README.md#클라이언트-연동-흐름)을 따른다.

## 호출 예시

```powershell
curl.exe -s -X POST http://127.0.0.1:8080/v1/tickets -H "X-Request-Id: demo-001" -d '{\"playerId\":\"p1\",\"gameMode\":\"elimination\"}'
```

응답 (JSON 이름은 camelCase, 상태는 enum 이름, 비어 있는 필드도 함께 온다):

```json
{"ticket":{"ticketId":"d1e8...","playerId":"p1","gameMode":"elimination","status":"TICKET_STATUS_QUEUED","createTime":"2026-12-08T06:41:00.181357100Z","assignment":null,"failureReason":""}}
```

같은 플레이어가 다시 참가하면 `409`와 기존 티켓 ID가 온다. 클라이언트는 이 ID로 폴링을 이어 간다.

```json
{"code":6,"message":"player already has an active ticket","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"PLAYER_ALREADY_QUEUED","domain":"matchmaking.v1","metadata":{"existing_ticket_id":"3b69..."}}]}
```

## 요청 ID

- 클라이언트가 `X-Request-Id`를 보내면 그 값을, 없거나 형식이 이상하면(영문·숫자·`._-` 1~64자가 아니면) 새로 만든 값을 쓴다.
- 응답 헤더 `X-Request-Id`로 돌려주고, gRPC 메타데이터 `x-request-id`로 뒤쪽 서비스에 넘긴다.
- 게이트웨이와 매치메이커 로그에 같은 `request_id`가 찍혀 한 요청을 두 서비스에서 이어 볼 수 있다.

```
게이트웨이  {"msg":"http request","method":"POST","path":"/v1/tickets","status":409,"request_id":"demo-003"}
매치메이커  {"msg":"grpc call","method":"/matchmaking.v1.MatchmakingService/CreateTicket","code":"AlreadyExists","request_id":"demo-003"}
```

두 서비스 모두 2~5초마다 오는 티켓 조회(폴링) 성공과 헬스 체크는 Debug로 남겨, 기본 로그가 폴링으로 덮이지 않게 한다.

## 구조

```
gateway/
├─ cmd/gateway/       진입점: 플래그, gRPC 연결, HTTP 서버, 정상 종료
└─ internal/gateway/  라우트 연결, 요청 ID·접근 로그·시간 제한 미들웨어, 문서, 헬스 체크
```

## 테스트

```powershell
go test ./gateway/...
```

- 가짜 매치메이커와 가짜 전적 서비스를 메모리 연결(`bufconn`)로 띄우고 실제 HTTP 요청을 보낸다. 게이트웨이는 다른 서비스의 `internal` 패키지를 import할 수 없어서, 생성된 gRPC 인터페이스(계약)만으로 시험한다.
- 라우트와 경로 파라미터, 409의 `existing_ticket_id` 유지, 요청 ID 전달, 시간 초과 시 `504`, 클라이언트가 매치 결과를 저장할 수 없는지, 전적 조회, `/readyz`를 확인한다.
- `cmd/gateway`의 테스트는 오류 상세 타입(`google.rpc.ErrorInfo`, `BadRequest`)이 바이너리에 등록됐는지 확인한다. 빠지면 409·400이 `500 failed to marshal error message`가 된다.

## 남은 작업

- 개발용 인증: 플레이어 JWT 검증, 매칭 API는 토큰의 플레이어 ID만 신뢰. 매치 결과 저장은 게임 서버만 (M2)
- OpenAPI 문서의 제목·버전과 상태 코드별 오류 응답 (`protoc-gen-openapiv2` 옵션)
