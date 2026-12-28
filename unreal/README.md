# Unreal (Lyra) 플러그인

Lyra 원본은 이 저장소에 포함하지 않는다 (Unreal EULA). 여기에는 **직접 작성한 플러그인과 Lyra 원본에 대한 최소한의 패치**만 둔다.

## 기준 버전

| 항목 | 버전 |
|---|---|
| Unreal Engine (소스 빌드) | `5.8.4-release` |
| Lyra Starter Game (Fab) | 엔진과 같은 버전 |
| Agones UE SDK 플러그인 | 클러스터에 설치한 Agones 버전과 같은 릴리스 |

## 구성

```
unreal/
├─ Plugins/
│  ├─ LyraAgones/          서버 전용 (ServerOnly 모듈)
│  │                       Agones Ready/Health/Shutdown, 매칭된 플레이어만 접속 허용
│  ├─ LyraMatchmaking/     클라이언트 전용 (ClientOnly 모듈)
│  │                       매치메이커 호출, 자동 접속, Quilkin 토큰 패킷 핸들러
│  ├─ ThirdParty/Agones/   (추가 예정) Agones 저장소의 sdks/unreal/Agones
│  └─ GameFeatures/        (추가 예정) 포트폴리오용 Experience/맵/규칙
└─ patches/                Lyra 원본을 꼭 고쳐야 할 때만 diff로 보관
```

| 플러그인 | 상태 |
|---|---|
| `LyraAgones` | 뼈대만 있음. 서버 시작 시 로그 한 줄 출력 |
| `LyraMatchmaking` | 뼈대만 있음. 클라이언트 시작 시 로그 한 줄 출력 |
| `ThirdParty/Agones` | 아직 없음. C단계에서 추가 |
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
- 서버 로그에 `LogLyraAgones: LyraAgones subsystem initialized`가 보이면 서버 플러그인이 로드된 것이다.
- 클라이언트 로그에 `LogLyraMatchmaking: LyraMatchmaking subsystem initialized`가 보이면 클라이언트 플러그인이 로드된 것이다.
- 서버 로그에 `LogLyraMatchmaking`이, 클라이언트 로그에 `LogLyraAgones`가 **없어야** 정상이다.
- 서버 로그에 `Join succeeded`가 보이면 접속된 것이다.
- 처음 접속할 때 클라이언트가 Niagara 에셋을 불러오다 죽을 수 있다(`Assertion failed: OtherPin`, 엔진 코드). 한 번 겪었고, 다시 띄우니 접속됐다.

## 원칙

- Lyra 에셋을 복제해서 플러그인에 넣지 않는다. 직접 만든 에셋이나, Lyra 에셋을 참조만 하는 에셋을 쓴다.
- Lyra 원본 수정은 패치로만 남기고 최소한으로 유지한다. 대부분은 Game Feature 플러그인과 서브시스템으로 해결한다.
- `.uasset`/`.umap`은 Git LFS로 관리된다 (`git lfs install` 필요).
