# 배포

Kubernetes에 올리는 매니페스트. 지금 목표는 minikube다(GKE 같은 클라우드 배포는 로드맵의 목표 밖).

| 경로 | 내용 | 상태 |
|---|---|---|
| `k8s/redis.yaml` | 매치메이커의 티켓 상태 저장소(대기열은 om-core). Redis 한 대 Deployment(디스크 저장 없음), Service(ClusterIP) | 작성됨 |
| `om-core/Dockerfile` | om-core(Open Match 2) 이미지. 공식 이미지는 버전 태그 없이 최신판만 있어서, `go.mod`에 고정한 버전을 소스에서 빌드한다 | 작성됨 |
| `k8s/om-core.yaml` | 매칭 대기열(om-core). memory 모드 한 대 Deployment(업데이트는 Recreate), Service(ClusterIP, 50581) | 작성됨 |
| `k8s/matchmaker.yaml` | 매치메이커(Go) Deployment, Service(ClusterIP, om-core가 부르는 MMF 50502 포함), RBAC(할당 권한만), ConfigMap. `redis.yaml`과 `om-core.yaml`을 먼저 적용한다 | 작성됨 |
| `k8s/gateway.yaml` | API 게이트웨이(Go) Deployment, Service(ClusterIP, 8080). 인증이 없는 동안은 클러스터 밖으로 열지 않는다 | 작성됨 |
| `k8s/lyra-fleet.yaml` | Lyra 데디서버 Fleet (모드별 `agones.dev/fleet` 라벨). Lyra 이미지 전에는 Agones `simple-game-server`로 | M5 |
| `k8s/lyra-fleetautoscaler.yaml` | Buffer 정책 FleetAutoscaler | M5 |
| `quilkin/` | Quilkin 프록시와 관리 서버(Agones 프로바이더), 필터 설정 | M6 |
| `monitoring/` | OTel Collector, Prometheus, Loki, Tempo, Grafana 대시보드 | M7 |

## minikube에 올리기

### 1. 게임 포트를 연 minikube 만들기

Docker 드라이버를 쓰는 minikube의 노드 IP(`192.168.49.2`)는 Windows에서 닿지 않고, `kubectl port-forward`는 UDP를 지원하지 않는다. 그래서 게임 서버가 쓸 UDP 포트를 PC의 `127.0.0.1`에 연다. 포트는 minikube를 **만들 때만** 정할 수 있어서, 이미 있으면 `minikube delete`로 지우고 다시 만든다.

```powershell
minikube start --driver=docker --cpus=4 --memory=6144 --ports=127.0.0.1:7000-7019:7000-7019/udp
```

Agones를 설치하고, 게임 서버에 그 범위의 포트만 주게 한다(기본은 7000~8000). 포트가 20개이므로 게임 서버도 20대까지 뜬다.

```powershell
kubectl create namespace agones-system
kubectl create -f https://raw.githubusercontent.com/googleforgames/agones/release-1.42.0/install/yaml/install.yaml
kubectl -n agones-system set env deploy/agones-controller MIN_PORT=7000 MAX_PORT=7019
```

매치메이커는 클라이언트에 노드 IP 대신 `127.0.0.1`을 준다(`matchmaker.yaml`의 `routing.direct.publicHost`).

```
클라이언트 ─UDP 127.0.0.1:7001─▶ Docker가 연 포트 ─▶ minikube 노드의 7001 ─▶ 게임 서버 Pod
```

### 2. 우리 서비스 올리기

저장소 루트에서 이미지를 만들고 Redis → om-core → 매치메이커 → 게이트웨이 순서로 적용한다.

```powershell
minikube image build -t matchmaker:dev -f services/matchmaker/Dockerfile .
minikube image build -t om-core:dev -f deploy/om-core/Dockerfile .
minikube image build -t gateway:dev -f gateway/Dockerfile .
kubectl apply -f deploy/k8s/redis.yaml
kubectl apply -f deploy/k8s/om-core.yaml
kubectl apply -f deploy/k8s/matchmaker.yaml
kubectl apply -f deploy/k8s/gateway.yaml
```

PC에서 게이트웨이를 부르려면 포트를 연결해 둔다.

```powershell
kubectl port-forward svc/gateway 8080:8080
```

매치메이커가 Redis보다 먼저 뜨면 종료했다가 Kubernetes가 다시 띄울 때 연결된다. om-core가 늦게 뜨면 그동안 `CreateTicket`이 실패한다.
매치메이커 설정의 주소(`redis.addr`, `openMatch.addr`, `openMatch.mmfHost`·`mmfPort`)와 게이트웨이의 `MATCHMAKER_ADDR`가 각 매니페스트의 Service와 맞는지는 `services/matchmaker/internal/config`의 테스트가 확인한다.

## 환경별 값

같은 매니페스트를 minikube와 GKE에서 함께 쓸 때 달라지는 값이다. GKE 열은 나중에 클라우드에 올릴 때를 위한 메모다(지금 목표 밖).

| 항목 | minikube | GKE |
|---|---|---|
| Redis | 클러스터 안 Redis 한 대(`redis.yaml`), 비밀번호 없음 | 관리형 Redis(Cluster 모드 끔). 비밀번호는 매치메이커의 `REDIS_PASSWORD` 환경 변수로 |
| om-core | memory 모드 한 대. 다시 뜨면 대기 티켓을 잊는다(그 티켓은 조회할 때 대기 시간이 지나 `EXPIRED`) | redis 모드(`OM_REDIS_WRITE_HOST`, `OM_REDIS_READ_HOST`)로 바꿔 여러 대. GKE 단계에서 정한다 |
| 매치메이커 노출 | 클러스터 내부(ClusterIP). 직접 호출은 `kubectl port-forward` | 클러스터 내부. 외부 요청은 API 게이트웨이가 받음 |
| Quilkin 노출 | NodePort | UDP LoadBalancer |
| 이미지 | `minikube image build` (매치메이커, om-core, 게이트웨이) | Artifact Registry |
| 클라이언트에 주는 게임 서버 주소 | `127.0.0.1`(`routing.direct.publicHost`)과 Agones가 준 포트 | 비워서 노드의 외부 IP를 그대로. M6부터는 Quilkin 프록시 주소 |
| 게임 서버 노드 | minikube 노드 1개 | Spot VM 노드 풀 |
