# 다른 PC에서 실행하기

Windows PC에서 엔진 소스를 빌드하지 않고 전체(클라이언트, 데디서버, 백엔드)를 띄우는 절차다.

> **아직 확인하지 않은 단계가 있다.** 지금까지는 소스로 빌드한 엔진으로만 확인했다. 런처 엔진으로 클라이언트를 빌드하는 3번과, 엔진 도커 이미지로 서버를 빌드하는 4번의 ①~③은 이 저장소의 플러그인으로 아직 해 보지 않았다.

## 1. 설치

| 설치할 것 | 용도 |
|---|---|
| Git (Git LFS 포함), Docker Desktop, minikube, kubectl, Helm | 저장소 받기, 백엔드와 데디서버 실행 |
| Visual Studio (C++ 게임 개발) | 클라이언트 빌드 |
| Epic Games Launcher의 엔진 5.8.4, Fab의 Lyra Starter Game 5.8 | 클라이언트 |
| 에픽 계정과 연결한 GitHub 계정 | 에픽의 엔진 도커 이미지 받기 |

엔진 도커 이미지만 약 80GB다. Go는 설치하지 않아도 된다(백엔드는 Docker 안에서 빌드한다).

## 2. 저장소를 받고 플러그인 넣기

```powershell
git lfs install
```
```powershell
git clone https://github.com/Jeonhyeongbin/PvpMatchMakerPractice.git
```

GitHub의 Download ZIP은 쓰지 않는다. 매칭 버튼(`W_Matchmaking.uasset`)이 LFS 파일이라 내용 없이 받아질 수 있다.

저장소 폴더에서 플러그인 네 개를 Lyra로 복사한다. 정션으로 연결하면 4번의 컨테이너 안에서 열리지 않는다.

```powershell
Copy-Item -Recurse unreal\Plugins\LyraAgones "<Lyra 폴더>\Plugins\"
```
```powershell
Copy-Item -Recurse unreal\Plugins\LyraMatchmaking "<Lyra 폴더>\Plugins\"
```
```powershell
Copy-Item -Recurse unreal\Plugins\ThirdParty\Agones "<Lyra 폴더>\Plugins\"
```
```powershell
Copy-Item -Recurse unreal\Plugins\ThirdParty\Quilkin "<Lyra 폴더>\Plugins\"
```

## 3. 클라이언트 빌드

`LyraStarterGame.uproject`를 우클릭해 **Generate Visual Studio project files**를 누르고, Visual Studio에서 `Development Editor`로 빌드한다.

## 4. 데디서버 빌드

런처 엔진은 서버를 빌드하지 못한다. 그래서 에픽의 엔진 도커 이미지 안에서 Linux 서버를 빌드하고, 결과만 꺼내 작은 이미지로 만든다.

```
Lyra 폴더 ─① 복사─▶ 엔진 컨테이너 ─② 빌드─▶ LinuxServer ─③ 꺼내기─▶ 내 PC ─④ 포장─▶ lyra-server:dev
```

**준비**

- Lyra의 `Source/LyraServer.Target.cs`에서 `bUseChecksInShipping = true;` 한 줄을 지운다. 이 값은 엔진까지 새로 컴파일해야 바꿀 수 있어서, 이미 빌드된 엔진은 이 줄이 있으면 빌드를 거부한다. Shipping과 Test 빌드에서 `check()`를 켜는 설정이라 `Development`인 우리 서버에는 영향이 없다.
- GitHub에서 `read:packages` 권한의 토큰을 만들어 로그인한다(비밀번호 자리에 토큰을 넣는다).

```powershell
docker login ghcr.io -u <GitHub 아이디>
```

**① Lyra를 컨테이너의 작업 공간으로 복사**

```powershell
docker run --rm -u root -v lyra-work:/work -v "<Lyra 폴더>:/src:ro" ghcr.io/epicgames/unreal-engine:dev-slim-5.8.4 bash -c "mkdir -p /work/Lyra && cd /src && tar --exclude=Binaries --exclude=Intermediate --exclude=Saved --exclude=DerivedDataCache -cf - . | tar -xf - -C /work/Lyra && chown -R ue4:ue4 /work"
```

**② 서버 빌드** (처음에는 40분쯤 걸린다)

```powershell
docker run --rm -v lyra-work:/work -v lyra-ddc:/home/ue4/.local/share/UnrealEngine -v lyra-zen:/home/ue4/.config/Epic ghcr.io/epicgames/unreal-engine:dev-slim-5.8.4 /home/ue4/UnrealEngine/Engine/Build/BatchFiles/RunUAT.sh BuildCookRun -project=/work/Lyra/LyraStarterGame.uproject -target=LyraServer -noP4 -utf8output -unattended -nodebuginfo -server -noclient -platform=Linux -serverplatform=Linux -serverconfig=Development -build -cook -stage -pak -archive -archivedirectory=/work/Packaged "-UbtArgs=-NoUBA"
```

**③ 결과 꺼내기**

```powershell
docker run --rm -u root -v lyra-work:/work -v "<결과 폴더>:/out" ghcr.io/epicgames/unreal-engine:dev-slim-5.8.4 cp -r /work/Packaged/LinuxServer /out/
```

**④ 이미지로 만들기** (저장소 폴더에서)

```powershell
docker build -t lyra-server:dev -f docker/lyra-server/Dockerfile "<결과 폴더>\LinuxServer"
```

이 이미지에는 Lyra 에셋과 엔진 코드가 들어가므로 공개 레지스트리에 올리지 않는다(EULA).

②에서 실행되지 않는 코드(unreachable code) 오류가 나면 Lyra의 `Plugins/CommonUser`에서 두 파일을 고친다.

- `CommonUserBasicPresence.cpp`: `return` 바로 뒤의 `break;`를 지운다.
- `CommonSessionSubsystem.cpp`: 첫 검색 결과로 `JoinSession`을 부르고 바로 `return`하는 `for` 문을, 반복 없이 첫 결과만 쓰게 바꾼다.

명령과 이 오류는 [Edgegap의 Lyra 예제](https://github.com/edgegap/game-sample-unreal-engine-lyra)를 참고했다.

## 5. minikube에 올리기

[deploy/README.md](../deploy/README.md#minikube에-올리기)를 1번부터 순서대로 한다. 3번에서 넣는 Lyra 서버 이미지는 위에서 만든 `lyra-server:dev`다.

## 6. 실행

게이트웨이를 연결하고 창을 켜 둔다.

```powershell
kubectl port-forward svc/gateway 8080:8080
```

새 창에서 아래 명령을 두 번 실행해 클라이언트를 두 개 띄운다.

```powershell
& "<엔진 폴더>\Engine\Binaries\Win64\UnrealEditor.exe" "<Lyra 폴더>\LyraStarterGame.uproject" -game -log -windowed -ResX=1280 -ResY=720
```

메인 메뉴에 서로 다른 아이디를 넣고 **매칭 시작**을 누른다. 20초쯤 뒤 두 클라이언트가 같은 서버로 들어가면 된다.
