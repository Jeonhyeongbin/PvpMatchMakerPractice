# Lyra 데디서버 이미지

> 초안이다. M1(Linux 서버 패키징)과 M5(minikube에 Lyra Fleet 배포)에서 실제 패키징 결과물로 검증한다.

## 준비

1. Linux 크로스 컴파일 툴체인 설치 (엔진 버전에 맞는 것, `LINUX_MULTIARCH_ROOT` 확인)
2. Lyra를 `LyraServer` 타깃, Linux 플랫폼으로 패키징
3. 패키징 결과의 `LinuxServer/` 폴더를 이 디렉터리에 복사 (`.gitignore`로 커밋되지 않음)

## 빌드

저장소 루트에서:

```powershell
docker build -t lyra-server:dev docker/lyra-server
```

minikube에서 바로 쓰려면:

```powershell
minikube image build -t lyra-server:dev docker/lyra-server
```

## 로컬 실행 확인

```powershell
docker run --rm -p 7777:7777/udp lyra-server:dev
```

클라이언트에서 `open 127.0.0.1:7777`로 접속되면 이미지가 정상이다.

## 메모

- 이미지 크기는 수 GB가 된다. GKE에서는 같은 리전의 Artifact Registry에 올려야 Pod 시작이 빠르다.
- 서버는 root로 실행하면 시작을 거부하므로 `ue` 사용자로 실행한다.
- 맵과 포트는 `CMD`를 덮어써서 바꾼다. Fleet 매니페스트의 `args`로 지정할 수 있다.
