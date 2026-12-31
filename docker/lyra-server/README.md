# Lyra 데디서버 이미지

패키징한 Linux용 `LyraServer`를 담는 이미지다. 컴파일과 쿠킹은 UE에서 하고, 여기서는 결과를 복사만 한다.
이미지에 Lyra 에셋과 엔진 코드가 들어가므로 공개 레지스트리에 올리지 않는다(EULA).

## 1. Linux 서버 패키징

Windows에서 한다. 엔진 버전에 맞는 Linux 크로스 컴파일 툴체인이 필요하다(`LINUX_MULTIARCH_ROOT` 확인). 플러그인은 [unreal/README.md](../../unreal/README.md)의 순서대로 먼저 연결한다. 소스로 빌드한 엔진이 없으면 에픽의 엔진 도커 이미지로 빌드한다([docs/setup.md](../../docs/setup.md#4-데디서버-빌드)).

서버와, 콘텐츠를 묶는 도구 `UnrealPak`을 컴파일한다.

```powershell
& "<엔진 폴더>\Engine\Build\BatchFiles\Build.bat" LyraServer Linux Development "-Project=<Lyra 폴더>\LyraStarterGame.uproject" -WaitMutex
```

```powershell
& "<엔진 폴더>\Engine\Build\BatchFiles\Build.bat" UnrealPak Win64 Development -WaitMutex
```

콘텐츠를 쿠킹하고 실행 파일과 함께 모은다.

```powershell
& "<엔진 폴더>\Engine\Build\BatchFiles\RunUAT.bat" BuildCookRun "-project=<Lyra 폴더>\LyraStarterGame.uproject" -noP4 -unattended -utf8output -server -noclient -platform=Linux -serverplatform=Linux -serverconfig=Development -target=LyraServer -skipbuild -nocompileeditor -skipbuildeditor -cook -stage -pak -iostore -nodebuginfo "-stagingdirectory=<패키징 폴더>"
```

## 2. 이미지 빌드

저장소 루트에서 실행한다. 빌드 컨텍스트로 패키징 결과를 바로 넘기므로 저장소로 복사하지 않는다.

```powershell
docker build -t lyra-server:dev -f docker/lyra-server/Dockerfile "<패키징 폴더>\LinuxServer"
```

이미지는 약 650MB다. 서버가 쓰지 않는 Vulkan 디버그 라이브러리(약 250MB)는 `Dockerfile.dockerignore`로 뺀다.

## 3. 실행 확인

**접속:** 서버만 띄우고 클라이언트에서 `open 127.0.0.1:7777`로 접속한다.

```powershell
docker run -d --rm --name lyra-server -p 127.0.0.1:7777:7777/udp lyra-server:dev
```

```powershell
docker stop lyra-server
```

**Ready와 Health:** Agones가 Pod에 넣어 주는 SDK 서버를 먼저 띄우고, 데디서버가 그 컨테이너의 네트워크를 함께 쓰게 한다. 그러면 Pod 안에서처럼 `localhost:9358`로 SDK 서버를 부른다.

```powershell
docker run -d --rm --name lyra-sdk us-docker.pkg.dev/agones-images/release/agones-sdk:1.42.0 --local --address=0.0.0.0
```

```powershell
docker run -d --rm --name lyra-server --network container:lyra-sdk lyra-server:dev
```

`docker logs lyra-server`에 `LogLyraAgones: Ready sent (GameServer local)`이 보이면 된다. 이때는 클라이언트가 접속할 수 없다. SDK 서버에 연결된 서버는 매치 명단에 있는 플레이어만 받는데, 로컬에는 명단이 없다. 끝나면 둘 다 멈춘다.

```powershell
docker stop lyra-server lyra-sdk
```

확인한 것: Ready와 Health, Windows 클라이언트(에디터의 `-game`) 접속, 접속한 플레이어가 있을 때 `SIGTERM`을 받아 1~2초 안에 정상 종료(종료 코드 143).

## 이렇게 만든 이유

| 정한 것 | 이유 |
|---|---|
| `ca-certificates` 설치 | 없으면 `LyraServer`가 종료 마지막에 `Signal 11`로 죽는다(종료 코드 139). HTTPS 서버의 인증서도 확인하지 못한다 |
| 일반 사용자(UID 1000)로 실행 | UE 엔진은 root로 실행하면 바로 종료한다 |
| `LyraServer.sh`를 쓰지 않음 | 셸이 첫 프로세스가 되어 `SIGTERM`이 `LyraServer`에 전달되지 않는다. 그러면 Pod를 내릴 때마다 유예 시간을 다 쓰고 강제 종료된다 |
| `stdbuf -oL`로 실행 | UE는 출력이 터미널이 아니면 로그를 모았다가 내보낸다. `kubectl logs`에 늦게 보이고, 서버가 갑자기 죽으면 마지막 로그가 사라진다 |

맵은 `CMD`를 덮어써서 바꾼다. Fleet 매니페스트의 `args`로 지정할 수 있다.
