# syntax=docker/dockerfile:1
#
# Lyra 데디서버 이미지 (초안 - D단계에서 검증 예정)
#
# 빌드 컨텍스트에 패키징된 Linux 서버(LinuxServer/)를 복사해 둔 뒤 빌드한다.
#   LinuxServer/
#   ├─ LyraServer.sh
#   └─ Lyra/Binaries/Linux/LyraServer
#
#   docker build -t lyra-server:dev docker/lyra-server
#
FROM ubuntu:22.04

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/*

# Unreal 서버는 root로 실행하는 것을 거부하므로 전용 사용자를 만든다.
RUN useradd --create-home --uid 1000 ue

WORKDIR /home/ue/server

# Windows에서 빌드하면 실행 권한이 사라질 수 있어 --chmod로 지정한다.
COPY --chown=ue:ue --chmod=755 LinuxServer/ ./

USER ue

# Agones가 이 컨테이너 포트를 노드의 hostPort에 연결한다. Fleet의 containerPort와 맞출 것.
EXPOSE 7777/udp

ENTRYPOINT ["./LyraServer.sh"]
CMD ["/ShooterMaps/Maps/L_Expanse", "-log", "-port=7777"]
