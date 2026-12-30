# 전적 서비스 (Go)

끝난 매치의 결과를 PostgreSQL에 저장하고, 플레이어의 전적을 돌려주는 gRPC 서비스다. 밖에서는 [API 게이트웨이](../../gateway/README.md)의 HTTP/JSON으로 부른다.

```
[Lyra 데디서버] ─HTTP/JSON─▶ [게이트웨이 :8080] ─gRPC─▶ [전적 서비스 :9091] ─▶ PostgreSQL
```

아직 만드는 중이다. 데디서버가 결과를 보내는 것과 Kubernetes 배포는 [로드맵의 M4](../../docs/roadmap.md#m4-전적-서비스와-db)에서 이어서 한다.

## API

계약은 [record.proto](../../proto/record/v1/record.proto)다.

| 하는 일 | HTTP (게이트웨이) | gRPC |
|---|---|---|
| 매치 결과 저장 | `POST /v1/matches` | `SaveMatch` |
| 전적 조회 | `GET /v1/players/{playerId}/stats` | `GetPlayerStats` |

- 같은 `matchId`를 다시 보내면 처음 저장한 결과를 그대로 두고 성공한다. 응답을 받지 못했으면 그대로 다시 보내면 된다.
- 기록이 없는 플레이어의 전적은 모두 0이다.
- 필요한 값이 없거나 잘못되면 `400`, 저장소 오류는 `500`이다. 전적 서비스가 꺼져 있으면 게이트웨이가 `503`을 준다.
- 아직 인증이 없어서 누구나 결과를 저장할 수 있다. 개발용 인증을 만들 때 게임 서버만 저장할 수 있게 막는다.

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

매치메이커가 없어도 전적 API는 쓸 수 있다. 브라우저에서 `http://127.0.0.1:8080/docs`를 열어 불러 본다.

| 플래그 | 환경 변수 | 기본값 | 설명 |
|---|---|---|---|
| `-addr` | | `:9091` | gRPC 주소 |
| `-db` | `RECORD_DB` | `postgres://postgres@127.0.0.1:55432/postgres` | PostgreSQL 접속 주소 |

테이블([schema.sql](internal/record/schema.sql))은 시작할 때 없으면 만든다. DB에 연결되지 않으면 바로 종료하고, 실행 중에 끊기면 DB가 돌아왔을 때 스스로 다시 연결한다.

## 테스트

```powershell
go test -tags integration ./services/record/...
```

저장과 조회는 하는 일이 거의 SQL이라 실제 PostgreSQL로 테스트한다(위의 `docker run`을 먼저 실행한다). `-tags integration`을 빼면 요청 검증만 확인하고 DB가 필요 없다.
