# Lyra 데디서버 이미지. 컴파일과 쿠킹은 UE에서 이미 끝났고, 여기서는 그 결과를 담기만 한다.
# 이미지에 Lyra 에셋과 엔진 코드가 들어가므로 공개 레지스트리에 올리지 않는다(EULA).
#
# 빌드 컨텍스트는 패키징 결과 폴더다. 만드는 방법은 같은 폴더의 README.md에 있다.
#   docker build -t lyra-server:dev -f docker/lyra-server/Dockerfile <패키징 폴더>/LinuxServer
#
# LyraServer는 glibc를 동적으로 링크하므로 distroless/static은 쓸 수 없다.
FROM ubuntu:22.04

# HTTPS 인증서 묶음(/etc/ssl/certs/ca-certificates.crt). 기본 이미지에는 없다.
# 없으면 LyraServer가 HTTPS 서버의 인증서를 확인하지 못하고, 종료 마지막에 Signal 11로 죽는다(종료 코드 139).
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates && rm -rf /var/lib/apt/lists/*

# UE 엔진은 root로 실행하면 바로 종료한다(엔진 코드에 있는 검사). 그래서 일반 사용자로 실행한다.
# Kubernetes의 runAsNonRoot가 확인할 수 있게 USER는 번호로 적는다.
RUN useradd --uid 1000 --create-home lyra
WORKDIR /server
COPY --chown=1000:1000 . .
USER 1000

EXPOSE 7777/udp

# UE는 출력이 터미널이 아니면 로그를 버퍼에 모았다가 내보낸다. 그러면 kubectl logs에 늦게 보이고,
# 서버가 갑자기 죽으면 마지막 로그가 사라진다. stdbuf -oL로 한 줄씩 바로 내보낸다.
# stdbuf는 LyraServer로 바뀌어 실행되므로(exec) 종료 신호(SIGTERM)는 LyraServer가 직접 받는다.
# 패키징 결과의 LyraServer.sh로 실행하면 셸이 신호를 받고 LyraServer에 넘기지 않는다.
ENTRYPOINT ["stdbuf", "-oL", "./LyraStarterGame/Binaries/Linux/LyraServer", "LyraStarterGame"]
CMD ["/ShooterMaps/Maps/L_Expanse", "-log", "-unattended"]
