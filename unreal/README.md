# Unreal (Lyra) 플러그인

Lyra 원본은 이 저장소에 포함하지 않는다 (Unreal EULA). 여기에는 **직접 작성한 플러그인과 Lyra 원본에 대한 최소한의 패치**만 둔다. 공식 플러그인 두 개(`ThirdParty/Agones`, `ThirdParty/Quilkin`)만 예외로 함께 둔다.

## 기준 버전

| 항목 | 버전 |
|---|---|
| Unreal Engine (소스 빌드) | `5.8.4-release` |
| Lyra Starter Game (Fab) | 엔진과 같은 버전 |
| Agones UE SDK 플러그인 | `v1.54.0` (SDK 서버 1.42.0과 동작 확인) |
| Quilkin UE 플러그인 | `v2026.12.0` (클러스터의 Quilkin과 같은 버전) |

## 구성

```
unreal/
├─ Plugins/
│  ├─ LyraAgones/          서버 전용 (ServerOnly 모듈)
│  │                       Agones Ready/Health/Shutdown, 매칭된 플레이어만 접속 허용, 매치 결과 전송
│  ├─ LyraMatchmaking/     클라이언트 전용 (ClientOnly 모듈)
│  │                       매치메이커 호출, 자동 접속
│  ├─ ThirdParty/Agones/   Agones 저장소의 sdks/unreal/Agones (Apache 2.0)
│  ├─ ThirdParty/Quilkin/  Quilkin 저장소의 sdks/ue5 (Apache 2.0). 클라이언트 전용
│  └─ GameFeatures/        (추가 예정) 포트폴리오용 Experience/맵/규칙
└─ patches/                Lyra 원본을 꼭 고쳐야 할 때만 diff로 보관
```

| 플러그인 | 상태 |
|---|---|
| `LyraAgones` | 맵 로드가 끝나면 Ready, 켜져 있는 동안 Health. 할당되면 매치메이커가 붙인 플레이어 명단을 읽고 매치를 처음부터 시작. 명단에 없는 플레이어의 접속을 거부. 매치가 끝나거나 60초 동안 아무도 없으면 결과를 전적 서비스로 보내고 Shutdown |
| `LyraMatchmaking` | 메인 메뉴에서 아이디를 넣고 버튼(또는 콘솔 명령)으로 참가와 취소, 매칭되면 자동 접속. 응답에 토큰이 있으면 Quilkin 플러그인에 넘긴다 ([아래](#quilkin을-거쳐-접속하기)) |
| `ThirdParty/Agones` | SDK 서버와의 HTTP 통신. 두 파일을 고침 ([아래](#agones-플러그인에서-고친-곳)) |
| `ThirdParty/Quilkin` | 클라이언트가 보내는 UDP 패킷 끝에 토큰 16바이트와 버전 1바이트를 붙인다. 세 파일을 고침 ([아래](#quilkin-플러그인에서-고친-곳)) |
| `GameFeatures/...` | 아직 없음. Game Feature 플러그인은 에디터에서 만들어야 해서(GameFeatureData 에셋 필요) 에디터 작업 때 생성 |

## Lyra 프로젝트에 적용하기

### 개발 중: 정션(junction)으로 연결 (추천)

플러그인을 복사하지 않고 이 저장소 폴더를 Lyra의 `Plugins/`에 연결한다.
Lyra에서 수정한 내용이 바로 이 저장소에 반영되므로 그대로 커밋하면 된다.

```powershell
New-Item -ItemType Junction -Path "C:\경로\Lyra\Plugins\LyraAgones" -Target "C:\경로\portfolio\unreal\Plugins\LyraAgones"
```
```powershell
New-Item -ItemType Junction -Path "C:\경로\Lyra\Plugins\LyraMatchmaking" -Target "C:\경로\portfolio\unreal\Plugins\LyraMatchmaking"
```
```powershell
New-Item -ItemType Junction -Path "C:\경로\Lyra\Plugins\Agones" -Target "C:\경로\portfolio\unreal\Plugins\ThirdParty\Agones"
```
```powershell
New-Item -ItemType Junction -Path "C:\경로\Lyra\Plugins\Quilkin" -Target "C:\경로\portfolio\unreal\Plugins\ThirdParty\Quilkin"
```

### 재현할 때: 복사

1. Fab에서 위 표와 같은 버전의 Lyra Starter Game을 받는다.
2. `unreal/Plugins/` 아래 폴더들을 Lyra 프로젝트의 `Plugins/`에 복사한다.
3. `unreal/patches/`의 패치를 적용한다 (있는 경우).
4. `LyraStarterGame.uproject` 우클릭 → **Generate Visual Studio project files** → 빌드.

## 동작 확인 (A단계)

서버와 클라이언트를 에디터 바이너리로 띄운다. 데디서버를 패키징하지 않아도 된다.

```powershell
UnrealEditor.exe "C:\경로\Lyra\LyraStarterGame.uproject" /ShooterMaps/Maps/L_Expanse -server -log -port=7777
```
```powershell
UnrealEditor.exe "C:\경로\Lyra\LyraStarterGame.uproject" -game -log -windowed -ResX=1280 -ResY=720
```

- 클라이언트 콘솔(`~`)에서 `open 127.0.0.1:7777`로 접속한다.
- 서버 로그에 `LogLyraAgones: Experience loaded, connecting to the Agones SDK server`가 보이면 서버 플러그인이 로드된 것이다.
- 클라이언트 로그에 `LogLyraMatchmaking: LyraMatchmaking subsystem initialized`가 보이면 클라이언트 플러그인이 로드된 것이다.
- 서버 로그에 `LogLyraMatchmaking`이, 클라이언트 로그에 `LogLyraAgones`가 **없어야** 정상이다.
- 서버 로그에 `Join succeeded`가 보이면 접속된 것이다.
- 처음 접속할 때 클라이언트가 Niagara 에셋을 불러오다 죽을 수 있다(`Assertion failed: OtherPin`, 엔진 코드). 한 번 겪었고, 다시 띄우니 접속됐다.

## 매칭 확인 (B단계)

1. Redis, om-core, 매치메이커([실행 방법](../services/matchmaker/README.md#실행))와 게이트웨이(`go run ./gateway/cmd/gateway`)를 띄운다.
2. 위 명령으로 데디서버를 7777에 띄운다. 매치메이커의 기본 설정은 가짜 할당기라 항상 `127.0.0.1:7777`을 배정한다.
3. 클라이언트를 두 개 띄우고, 메인 메뉴 오른쪽에 서로 다른 아이디를 넣고 **매칭 시작**을 누른다. `elimination`은 2명부터 매칭되고, 8명이 모이지 않으면 20초를 기다렸다가 시작한다.
4. 두 클라이언트가 같은 서버로 접속하고, 서버 로그에 `Join succeeded`가 두 번 보이면 된다.

| 콘솔 명령 | 하는 일 |
|---|---|
| `Matchmake elimination chulsoo` | 아이디 `chulsoo`로 매칭 시작 버튼을 누른 것과 같다. 다른 게임 모드도 넣을 수 있다 |
| `CancelMatchmaking` | 취소 버튼과 같다 |

게이트웨이 주소는 기본이 `http://127.0.0.1:8080`이고, Lyra의 `Config/DefaultGame.ini`에서 바꾼다.

```ini
[/Script/LyraMatchmaking.LyraMatchmakingSubsystem]
GatewayUrl=http://127.0.0.1:8080
```

- 버튼의 모양은 플러그인의 위젯 블루프린트 `W_Matchmaking`이, 동작은 C++ 부모 클래스 `ULyraMatchmakingWidget`이 맡는다. 버튼으로 참가할 게임 모드는 위젯의 `GameMode` 값이다.
- Lyra 에셋은 고치지 않는다. 게임의 기본 맵이 시작될 때 플러그인이 위젯을 띄운다.
- 위젯은 코드에서 경로로만 참조한다. 클라이언트를 패키징할 때는 이 플러그인의 콘텐츠(`/LyraMatchmaking`)를 항상 쿠킹하도록 설정해야 한다.

### Quilkin을 거쳐 접속하기

매칭 응답의 `assignment.routingToken`이 비어 있지 않으면, `LyraMatchmaking`이 그 토큰을 Quilkin 플러그인에 넘기고 켠다. 그 뒤로 클라이언트가 보내는 모든 패킷 끝에 토큰이 붙는다.

- 플러그인은 접속용 소켓이 만들어질 때 토큰을 복사하므로, `ClientTravel`보다 먼저 넘긴다.
- 토큰이 비어 있으면(매치메이커의 `routing.mode: direct`) 끄고, 게임 서버에 바로 접속한다.
- 메인 메뉴로 돌아오면 끈다. 계속 켜 두면 Lyra 메뉴의 방 만들기, 방 찾기로 접속할 때도 토큰이 붙어, 상대가 패킷을 읽지 못한다.
- 클라이언트 로그의 `Matched, connecting to ... (through Quilkin)`과 `LogQuilkin: Initialising PacketHandler: Packet Handling: Enabled`로 확인한다.

## Agones 확인 (C단계)

Kubernetes 없이 로컬 SDK 서버로 확인한다. Agones가 게임 서버 Pod에 넣어 주는 SDK 서버와 같은 프로그램이고, 상태를 자기 메모리에만 둔다.

```powershell
docker run --rm -p 127.0.0.1:9358:9358 us-docker.pkg.dev/agones-images/release/agones-sdk:1.42.0 --local --address=0.0.0.0
```

A단계의 명령으로 데디서버를 띄우면 이렇게 보인다.

| 로그 | 뜻 |
|---|---|
| 서버: `LogLyraAgones: Experience loaded, connecting to the Agones SDK server` | 맵 로드가 끝나 SDK 서버를 찾기 시작함 |
| 서버: `LogLyraAgones: Ready sent (GameServer ...)` | SDK 서버가 응답해 Ready를 보냄 (5초마다 확인하므로 최대 5초 뒤) |
| 서버: `LogLyraAgones: Allocated for match ..., 2 players: ...` | 할당된 것을 알아차리고 플레이어 명단을 읽음. 로컬 SDK 서버는 할당하지 않으므로 [minikube](../deploy/README.md)에서만 보인다 |
| 서버: `LogLyraAgones: Match started` | 할당된 뒤 맵을 다시 열어 매치를 처음부터 시작함 |
| 서버: `LogLyraAgones: Rejected player ...: not in this match` | 명단에 없는 플레이어의 접속을 거부함. 로컬 SDK 서버와 함께 띄우면 명단이 없어서 누가 접속해도 보인다 |
| 서버: `LogLyraAgones: Player ... left: 2 eliminations, 1 deaths` | 나간 플레이어의 점수를 보관함 |
| 서버: `LogLyraAgones: Sending match result: {...}` | 매치가 끝났거나 모두 나가서 플레이어별 결과를 전적 서비스로 보냄 |
| 서버: `LogLyraAgones: Match result saved` | 전적 서비스가 저장함. 실패하면 `Could not save the match result`와 이유가 나온다 |
| 서버: `LogLyraAgones: Requesting shutdown: ...` | 결과를 보냈거나(`match ended`) 보낼 결과가 없어서(`no players`) Shutdown을 보냄. 이것도 minikube에서만 보인다 |
| SDK 서버: `Ready request has been received!` | Ready가 도착함 |
| SDK 서버: `Health Ping Received!` | Health가 도착함 (10초마다) |

- Ready는 서버가 켜져 있는 동안 한 번만 보낸다. 할당된 뒤에 다시 보내면 Agones가 이 서버를 빈 서버로 되돌린다.
- 할당은 `WatchGameServer`로 알아차린다. SDK 서버가 GameServer가 바뀔 때마다 WebSocket으로 알려 준다. 구독을 시작할 때도 지금 상태를 한 번 보내 주므로, Ready 직후에 할당되어도 놓치지 않는다.
- Linux용 데디서버를 패키징해 컨테이너로 확인하는 방법은 [docker/lyra-server/README.md](../docker/lyra-server/README.md)에 있다.
- SDK 서버 없이 데디서버를 띄워도 게임은 그대로 동작한다. 다만 SDK 서버를 계속 찾으므로 `LogHttp` 경고가 반복된다.

### 할당되면 매치를 처음부터 시작하기

Lyra는 플레이어가 없어도 매치를 시작하고, 제한 시간(12분)이 지나면 끝낸다. 그대로 두면 11분째 비어 있던 서버에 할당된 플레이어는 1분 만에 매치가 끝난다.
그래서 할당되면 맵을 다시 열어(`UWorld::ServerTravel`) 매치를 처음부터 시작한다.

- 맵을 다시 여는 데 0.5초쯤 걸린다. 그사이에 접속한 클라이언트는 엔진이 맵을 한 번 더 읽게 하므로 몇 초 늦게 들어간다. 매치 앞에 준비 시간(30초)이 있어서 전투 전에 도착한다.
- 할당되는 순간 빈 서버가 다음 판으로 넘어가려고 맵을 열던 중이면 또 열지 않는다(엔진이 `ServerTravel`을 무시한다). 지금 열리는 맵이 새 매치가 된다.

### 아이디로 플레이하기

메인 메뉴에 입력한 아이디가 그대로 플레이어 ID다. 가입과 비밀번호가 없고, 서버에 계정을 저장하지도 않는다.

- 영문과 숫자로 20자까지 쓴다. 대소문자는 구분하지 않는다(소문자로 바꿔 보낸다). 아이디가 매치 명단(쉼표로 이은 문자열)과 전적 조회 주소에 그대로 들어가기 때문이다.
- 아이디가 없으면 엔진이 PC 단위로 ID를 만드는데, 같은 PC에서 함께 켠 두 번째 클라이언트는 켤 때마다 ID가 바뀌어 전적이 이어지지 않았다.
- 비밀번호가 없으므로 남의 아이디를 넣어도 막지 않는다.

### 매칭된 플레이어만 접속시키기

1. 클라이언트(`LyraMatchmaking`)는 입력한 아이디로 매칭을 요청하고, 같은 값을 엔진의 플레이어 ID로도 정한다(`ULocalPlayer::SetCachedUniqueNetId()`). 엔진은 접속할 때 이 ID를 서버로 보낸다.
2. 서버(`LyraAgones`)는 접속을 받아들이기 직전에 불리는 엔진 이벤트(`FGameModeEvents::OnGameModePreLoginEvent()`)에서 그 ID가 명단에 있는지 본다. 없으면 `You are not in this match.`로 거부한다.

- 할당되기 전에는 명단이 비어 있으므로 모두 거부한다. 매치 전에 들어와 기다리는 플레이어가 없게 한다.
- SDK 서버에 연결된 뒤부터 검사한다. SDK 서버 없이 직접 띄운 서버(에디터의 `-server`, `docker run`)에는 아무나 접속할 수 있다. 로컬 SDK 서버를 함께 띄우면 명단이 없어서 모두 거부된다.
- 클라이언트가 보낸 ID가 진짜 그 사람인지는 확인하지 못한다. 남의 아이디로 들어오는 것은 인증을 넣을 때 막는다.

### 매치 결과 보내기

매치가 끝나거나 모두 나가면 서버가 플레이어별 결과를 [전적 서비스](../services/record/README.md)의 `POST /v1/matches`로 보낸다. 클라이언트가 쓰는 게이트웨이는 거치지 않는다.

| 값 | 어디서 읽나 |
|---|---|
| 매치 ID, 게임 모드 | 매치메이커가 할당할 때 GameServer에 붙인 어노테이션과 라벨 |
| 처치, 죽음 | Lyra가 `ALyraPlayerState`에 쌓은 점수(`ShooterGame.Score.Eliminations`, `ShooterGame.Score.Deaths`). 다른 팀에게 당한 것만 센다(자폭은 세지 않는다) |
| 준 피해, 받은 피해 | Lyra가 피해를 줄 때마다 보내는 메시지(`Lyra.Damage.Message`)를 받아 더한다. 스스로 입은 피해는 세지 않고, 남은 체력보다 큰 피해는 남은 체력까지만 센다(체력이 10 남았을 때 30을 맞으면 10) |
| 승패 | 팀 점수(`ULyraTeamSubsystem`)가 가장 높은 팀이 이긴다. 동점이면 이긴 사람이 없다. 모두 나간 팀은 점수가 높아도 이기지 못한다 |

- 처치, 죽음, 승패는 맵을 다시 열기 직전(`FWorldDelegates::OnSeamlessTravelStart`)에 읽는다. 맵을 옮기면 점수가 사라진다. 피해량은 Lyra가 쌓아 두지 않아서, 매치 중에 `LyraAgones`가 직접 더한다.
- 응답을 받은 뒤에 종료한다. 5초 안에 응답이 없으면 포기하고 종료한다. 다시 보내지 않으며, 보내려던 결과는 서버 로그에 남는다.
- 도중에 나간 플레이어는 패배로 보낸다. Lyra가 나간 플레이어의 점수를 바로 지우므로, 지우기 직전에 불리는 엔진 이벤트(`FGameModeEvents::OnGameModeLogoutEvent()`)에서 점수를 보관한다. 다시 들어오면 점수가 0부터 다시 쌓이므로 보관한 점수에 더하고, 승패는 끝났을 때의 팀으로 정한다.
- 모두 나가면 60초 뒤 모두 패배로 보내고 종료한다. 아무도 들어온 적이 없으면 보내지 않는다.
- 메인 메뉴에 입력한 아이디가 그대로 플레이어 ID다. 같은 아이디면 어느 클라이언트에서 켜도 전적이 이어진다.
- 전적 서비스 주소는 환경 변수 `RECORD_URL`(예: `http://127.0.0.1:8082`)로 받는다. 없으면 보내지 않고 종료한다. Fleet에서는 `lyra-fleet.yaml`이 넣어 준다.
- 승패는 `elimination`(팀 데스매치) 기준이다. 점령전처럼 다른 점수로 이기는 모드를 추가하면 함께 고쳐야 한다.

minikube 없이 확인하려면 로컬 SDK 서버에 명단이 있는 GameServer 파일을 주고(`-f`), `POST http://127.0.0.1:9358/allocate`로 할당된 상태를 만든다.

### 서버가 스스로 종료하기

할당된 서버만 스스로 종료한다. 할당을 기다리는 빈 서버와 직접 띄운 서버는 종료하지 않는다.

| 언제 | 어떻게 아는가 |
|---|---|
| 매치가 끝남 | Lyra는 결과 화면이 끝나면 다음 판을 하려고 맵을 다시 연다(`ULyraSystemStatics::PlayNextGame`). 맵이 다 열리면 불리는 엔진 이벤트 `FCoreUObjectDelegates::PostLoadMapWithWorld`를 받는다. 할당된 뒤 처음 불린 것은 매치의 시작이고, 두 번째가 끝이다. 옮기는 도중에 종료하면 Lyra 코드에서 `Signal 11`로 죽으므로 다 열린 뒤에 요청한다. 결과 전송이 아직 끝나지 않았으면 끝날 때까지 기다린다 |
| 60초 동안 아무도 없음 | 5초마다 접속한 플레이어 수를 본다. 모두 나간 경우와, 할당됐는데 아무도 들어오지 않은 경우를 함께 처리한다 |

- `Shutdown()`은 요청만 한다. Agones가 서버를 지우면서 `SIGTERM`을 보내면 `LyraServer`가 종료하고, Fleet이 새 서버를 띄운다.
- 60초는 맵을 읽고 접속하는 시간과, 끊겼다가 다시 접속하는 시간이다. 클라이언트가 갑자기 꺼지면 엔진이 끊김을 알아차리는 시간(`ConnectionTimeout`, 60초)이 더 걸린다.
- 매치메이커가 시간 초과로 할당을 포기했는데 Agones에서는 할당된 서버도 이 규칙으로 정리된다.

### Agones 플러그인에서 고친 곳

고친 줄에는 `[수정됨: 이 저장소에서 바꾼 줄]` 주석을 달았다. 버전을 올릴 때 다시 확인한다.

| 파일 | 이유 |
|---|---|
| `AgonesSubsystem.cpp`의 `ShouldCreateSubsystem` | 원본은 Server 타깃 빌드에서만 켜진다. 에디터의 `-server` 실행에서도 켜지게 했다 |
| `Classes.h`의 JSON 키 (세 줄) | UE 5.8에서 JSON 키의 타입이 `FString`이 아니게 되어 컴파일되지 않는다 |

### Quilkin 플러그인에서 고친 곳

`QuilkinGameMessageProtocol.h`의 고친 줄에는 같은 주석을 달았다. 버전을 올릴 때 다시 확인한다.

| 파일 | 이유 |
|---|---|
| `Quilkin.uplugin`의 모듈 종류 | `Runtime`을 `ClientOnly`로 바꿨다. 토큰은 클라이언트만 붙인다 |
| `QuilkinGameMessageProtocol.h` (두 줄) | UE 5.8에 없는 `UE_NODISCARD`를 `[[nodiscard]]`로 바꿨다 |
| `Private/Tests` 폴더와 `Quilkin.build.cs`의 그 경로 | 넣지 않았다. 원본의 테스트 24개는 UE 5.8에서 모두 통과하는 것을 확인했다(테스트도 `EAutomationTestFlags_ApplicationContextMask`로 이름을 바꿔야 컴파일된다) |

원본 저장소의 [이슈 1298](https://github.com/EmbarkStudios/quilkin/issues/1298)(토큰이 1바이트 밀림)은 우리 설정에서는 생기지 않는다. 플러그인은 토큰 뒤에 버전 1바이트를 더 붙이므로, `quilkin.yaml`의 필터가 그 1바이트를 먼저 떼어낸다.

## 원칙

- Lyra 에셋을 복제해서 플러그인에 넣지 않는다. 직접 만든 에셋이나, Lyra 에셋을 참조만 하는 에셋을 쓴다.
- Lyra 원본 수정은 패치로만 남기고 최소한으로 유지한다. 대부분은 Game Feature 플러그인과 서브시스템으로 해결한다.
- `.uasset`/`.umap`은 Git LFS로 관리된다 (`git lfs install` 필요).
