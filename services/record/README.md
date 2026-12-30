# 전적 서비스 (Go)

끝난 매치의 결과를 PostgreSQL에 저장하고, 플레이어의 전적을 돌려주는 서비스다.

```
[클라이언트]    ─HTTP/JSON─▶ [게이트웨이 :8080] ─gRPC─▶ [전적 서비스 :9091] ─▶ PostgreSQL
[Lyra 데디서버] ─HTTP/JSON─────────────────────────▶ [전적 서비스 :8082]
```

데디서버는 게이트웨이를 거치지 않는다. 게이트웨이는 클라이언트가 쓰는 곳이라, 저장 주소를 두면 클라이언트가 결과를 지어내 보낼 수 있다.

데디서버가 결과를 모으는 방법은 [UE 문서](../../unreal/README.md#매치-결과-보내기)에, Kubernetes에 올리는 방법은 [배포 문서](../../deploy/README.md#minikube에-올리기)에 있다.

## API

계약은 [record.proto](../../proto/record/v1/record.proto)다.

| 하는 일 | 누가 | HTTP | gRPC |
|---|---|---|---|
| 매치 결과 저장 | 데디서버 | 전적 서비스(8082)의 `POST /v1/matches` | `SaveMatch` |
| 전적 조회 | 클라이언트 | 게이트웨이(8080)의 `GET /v1/players/{playerId}/stats` | `GetPlayerStats` |

- 같은 `matchId`를 다시 보내면 처음 저장한 결과를 그대로 두고 성공한다. 응답을 받지 못했으면 그대로 다시 보내면 된다.
- 전적은 매치 수, 승리, 처치, 죽음, 준 피해(`damageDealt`), 받은 피해(`damageTaken`)의 합이다. 기록이 없는 플레이어는 모두 0이다.
- 필요한 값이 없거나 잘못되면 `400`, 저장소 오류는 `500`이다. 전적 서비스가 꺼져 있을 때 조회하면 게이트웨이가 `503`을 준다.
- 저장 요청이 정말 데디서버에서 왔는지는 확인하지 않는다. 그래서 전적 서비스의 포트는 클러스터 밖으로 열지 않는다.

## 실행

```powershell
docker run -d --rm --name record-pg -e POSTGRES_HOST_AUTH_METHOD=trust -p 127.0.0.1:55432:5432 postgres:18-alpine
```
```powershell
go run ./services/record/cmd/record
```
```powershell
go run ./gateway/cmd/gateway
```

데디서버처럼 결과를 하나 저장하고, 게이트웨이로 전적을 조회한다. 매치메이커는 없어도 된다.

```powershell
curl.exe -s -X POST http://127.0.0.1:8082/v1/matches -d '{\"matchId\":\"m1\",\"gameMode\":\"elimination\",\"players\":[{\"playerId\":\"p1\",\"won\":true,\"eliminations\":5,\"deaths\":3,\"damageDealt\":620,\"damageTaken\":410}]}'
```
```powershell
curl.exe -s http://127.0.0.1:8080/v1/players/p1/stats
```

| 플래그 | 환경 변수 | 기본값 | 설명 |
|---|---|---|---|
| `-addr` | | `:9091` | gRPC 주소 (게이트웨이가 부름) |
| `-http` | | `:8082` | 매치 결과를 받는 HTTP 주소 (데디서버가 부름) |
| `-db` | `RECORD_DB` | `postgres://postgres@127.0.0.1:55432/postgres` | PostgreSQL 접속 주소 |

테이블([schema.sql](internal/record/schema.sql))은 시작할 때 없으면 만들고, 나중에 추가한 열도 그때 넣는다(저장된 전적은 그대로 남는다). DB에 연결되지 않으면 바로 종료하고, 실행 중에 끊기면 DB가 돌아왔을 때 스스로 다시 연결한다.

## 테스트

```powershell
go test -tags integration ./services/record/...
```

저장과 조회는 하는 일이 거의 SQL이라 실제 PostgreSQL로 테스트한다(위의 `docker run`을 먼저 실행한다). `-tags integration`을 빼면 요청 검증만 확인하고 DB가 필요 없다.
