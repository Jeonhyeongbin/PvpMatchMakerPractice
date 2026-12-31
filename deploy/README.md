# 배포

Kubernetes에 올리는 매니페스트. 지금 목표는 minikube다(GKE 같은 클라우드 배포는 로드맵의 목표 밖).

| 경로 | 내용 | 상태 |
|---|---|---|
| `chart/` | 아래 `templates/`를 한 번에 설치하는 Helm 차트. 환경마다 달라지는 값(이미지, 클라이언트에 줄 주소, 서버 수)은 `values.yaml`에 모았다 | 작성됨 |
| `chart/templates/redis.yaml` | 매치메이커의 티켓 상태 저장소(대기열은 om-core). Redis 한 대 Deployment(디스크 저장 없음), Service(ClusterIP) | 작성됨 |
| `om-core/Dockerfile` | om-core(Open Match 2) 이미지. 공식 이미지는 버전 태그 없이 최신판만 있어서, `go.mod`에 고정한 버전을 소스에서 빌드한다 | 작성됨 |
| `chart/templates/om-core.yaml` | 매칭 대기열(om-core). memory 모드 한 대 Deployment(업데이트는 Recreate), Service(ClusterIP, 50581) | 작성됨 |
| `chart/templates/matchmaker.yaml` | 매치메이커(Go) Deployment, Service(ClusterIP, om-core가 부르는 MMF 50502 포함), RBAC(할당 권한만), ConfigMap. | 작성됨 |
| `chart/templates/gateway.yaml` | API 게이트웨이(Go) Deployment, Service(ClusterIP, 8080). 인증이 없는 동안은 클러스터 밖으로 열지 않는다 | 작성됨 |
| `chart/templates/postgres.yaml` | 매치 결과 저장소. PostgreSQL 한 대 StatefulSet(디스크 1Gi), Service(5432) | 작성됨 |
| `chart/templates/record.yaml` | 전적 서비스(Go) Deployment, Service(ClusterIP. gRPC 9091은 게이트웨이가, HTTP 8082는 데디서버가 부른다) | 작성됨 |
| `chart/templates/lyra-fleet.yaml` | Lyra 데디서버 Fleet. `elimination` 모드만 있고 `controlpoints`는 아직 없다 | 작성됨 |
| `chart/templates/lyra-fleetautoscaler.yaml` | Lyra 서버 수 자동 조절(FleetAutoscaler, Buffer 정책). 빈 서버를 2대 남기고, 전체는 5대까지 | 작성됨 |
| `chart/templates/quilkin.yaml` | 게임 패킷을 토큰에 맞는 게임 서버로 넘기는 UDP 프록시(Quilkin). Agones를 지켜보는 컨트롤 플레인과 패킷을 넘기는 프록시가 각각 Deployment 한 대, 필터 설정(ConfigMap), RBAC(컨트롤 플레인만, 읽기만) | 작성됨 |
| `monitoring/` | OTel Collector, Prometheus, Loki, Tempo, Grafana 대시보드 | M7 |

## minikube에 올리기

### 1. 게임 포트를 연 minikube 만들기

Docker 드라이버를 쓰는 minikube의 노드 IP(`192.168.49.2`)는 Windows에서 닿지 않고, `kubectl port-forward`는 UDP를 지원하지 않는다. 그래서 게임 서버가 쓸 UDP 포트를 PC의 `127.0.0.1`에 연다. 포트는 minikube를 **만들 때만** 정할 수 있어서, 이미 있으면 `minikube delete`로 지우고 다시 만든다.

```powershell
minikube start --driver=docker --cpus=4 --memory=6144 --ports=127.0.0.1:7000-7019:7000-7019/udp
```

Agones를 설치하고, 게임 서버에 7001~7019 포트만 주게 한다(기본은 7000~8000). 첫 번째 포트인 7000은 Quilkin이 쓴다. 게임 서버는 19대까지 뜬다.

```powershell
kubectl create namespace agones-system
kubectl create -f https://raw.githubusercontent.com/googleforgames/agones/release-1.42.0/install/yaml/install.yaml
kubectl -n agones-system set env deploy/agones-controller MIN_PORT=7001 MAX_PORT=7019
```

매치메이커는 클라이언트에 게임 서버 주소 대신 Quilkin 프록시의 주소 `127.0.0.1:7000`과 매치의 토큰을 준다(`matchmaker.yaml`의 `routing.quilkin`). 어느 게임 서버로 갈지는 Quilkin이 토큰을 보고 정한다.

```
클라이언트 ─UDP 127.0.0.1:7000─▶ Docker가 연 포트 ─▶ minikube 노드의 7000(Quilkin 프록시) ─▶ 게임 서버 Pod(노드의 7001~7019)
```

### 2. 서비스 이미지 만들기

저장소 루트에서 실행한다.

```powershell
minikube image build -t matchmaker:dev -f services/matchmaker/Dockerfile .
minikube image build -t om-core:dev -f deploy/om-core/Dockerfile .
minikube image build -t gateway:dev -f gateway/Dockerfile .
minikube image build -t record:dev -f services/record/Dockerfile .
```

minikube 안에서 기본 이미지를 받지 못하면(`ERROR: failed to solve`) PC에서 `docker build`로 만들고, 아래 Lyra 서버처럼 파일로 옮긴다. 이때도 명령은 성공한 것처럼 끝나므로 출력을 확인한다.

### 3. Lyra 서버 이미지 넣기

Lyra 서버 이미지를 만들고([이미지 문서](../docker/lyra-server/README.md)) minikube에 넣는다.

```powershell
minikube image load lyra-server:dev
```

`minikube image load`가 `wmic` 오류로 실패하면(최신 Windows 11에는 `wmic`이 없다) 파일로 옮긴다.

```powershell
docker save -o lyra-server.tar lyra-server:dev
docker cp lyra-server.tar minikube:/home/docker/lyra-server.tar
docker exec minikube docker load -i /home/docker/lyra-server.tar
```

### 4. 한 번에 설치하기

Helm이 없으면 설치한다(4.3.3으로 확인했다).

```powershell
go install helm.sh/helm/v4/cmd/helm@v4.3.3
```

Helm도 `kubectl`처럼 지금 선택된 클러스터에 설치한다. `kubectl config current-context`가 `minikube`인지 먼저 본다.

```powershell
helm install lyra deploy/chart
kubectl get gameservers
```

| 하려는 일 | 명령 |
|---|---|
| yaml이나 `values.yaml`을 고친 뒤 반영 | `helm upgrade lyra deploy/chart` |
| 매치메이커 설정(ConfigMap)을 고친 뒤 반영 | 위 명령 뒤에 `kubectl rollout restart deployment/matchmaker` (매치메이커는 설정을 시작할 때만 읽는다) |
| 모두 지우기 | `helm uninstall lyra` |
| 저장된 전적까지 지우기 | 위 명령 뒤에 `kubectl delete pvc data-postgres-0` |

값은 `values.yaml`을 고쳐서 바꾼다. `--set`으로 바꾼 값은 다음 `helm upgrade`에도 남아 `values.yaml`보다 먼저 쓰인다(`--reset-values`로 되돌린다).

이미지를 같은 태그(`:dev`)로 다시 만들면 yaml이 바뀌지 않아 `helm upgrade`로는 Pod가 바뀌지 않는다. `kubectl rollout restart deployment/<이름>`으로 다시 띄운다(Lyra 서버는 `kubectl delete gameserver <이름>`).

서버가 `Ready`가 되면 게이트웨이의 포트를 연결해 둔다.

```powershell
kubectl port-forward svc/gateway 8080:8080
```

Lyra 클라이언트 두 개에서 메인 메뉴에 서로 다른 아이디를 넣고 매칭 시작을 누른다. 최대 20초(`maxWait`) 뒤 매칭되어 같은 서버로 접속한다.

클라이언트를 에디터(`-game`)로 띄우면 총을 쏠 때 서버 로그에 `Received invalid tag net index` 오류가 한 번 나온다. 에디터와 패키징한 서버의 게임플레이 태그 목록이 달라서다. 매칭과 전적에는 영향이 없었다.

매치가 끝나거나 60초 동안 아무도 없으면 서버가 스스로 종료하고, Fleet이 새 서버로 채운다.

이때 전적이 저장된다. 도중에 나간 플레이어는 패배로 남는다. 플레이어 ID는 메인 메뉴에 입력한 아이디(소문자)다. DB에서 보거나 게이트웨이로 조회한다.

```powershell
kubectl exec postgres-0 -- psql -h 127.0.0.1 -U postgres -c "select * from match_players"
```
```powershell
curl.exe -s http://127.0.0.1:8080/v1/players/<플레이어 ID>/stats
```

Quilkin 프록시가 지금 알고 있는 게임 서버와 토큰은 관리용 HTTP로 본다. 할당된 서버만 나온다.

```powershell
kubectl port-forward deploy/quilkin-proxy 8000:8000
```
```powershell
curl.exe -s http://127.0.0.1:8000/config
```

서버 수는 `values.yaml`의 `bufferSize`와 `maxReplicas`에 따라 Agones가 30초마다 맞춘다. 서버가 늘고 주는 것은 `kubectl get fleet -w`로 본다.

| 사용 중인 서버 | 전체 서버 (사용 중 + 빈 서버 2대, 최대 5대) |
|---|---|
| 0대 | 2대 |
| 1대 | 3대 |
| 3대 이상 | 5대 |

줄일 때는 빈 서버만 지운다. 매치가 진행 중인 서버(`Allocated`)는 지우지 않는다. `helm upgrade`를 해도 서버 수는 그대로다(`lyra-fleet.yaml`에 `replicas`를 적지 않았다).

### 참고

모두 한꺼번에 뜨므로 순서는 정해져 있지 않다. 매치메이커가 Redis보다, 전적 서비스가 PostgreSQL보다 먼저 뜨면 종료했다가 Kubernetes가 다시 띄울 때 연결된다. 그래서 설치 직후 `RESTARTS`가 1~2번 올라가는 것은 정상이다. om-core가 늦게 뜨면 그동안 `CreateTicket`이 실패한다.
매치메이커 설정의 주소(`redis.addr`, `openMatch.addr`, `openMatch.mmfHost`·`mmfPort`)와 게이트웨이의 `MATCHMAKER_ADDR`·`RECORD_ADDR`, Fleet의 `RECORD_URL`, 전적 서비스의 `RECORD_DB`가 각 매니페스트의 Service와 맞는지, `fleetSelector`와 `portName`이 Fleet과 맞는지, `routing.quilkin`의 포트와 토큰 크기가 `quilkin.yaml`과 맞는지는 `services/matchmaker/internal/config`의 테스트가 확인한다.

## 환경별 값

같은 매니페스트를 minikube와 GKE에서 함께 쓸 때 달라지는 값이다. GKE 열은 나중에 클라우드에 올릴 때를 위한 메모다(지금 목표 밖).

| 항목 | minikube | GKE |
|---|---|---|
| Redis | 클러스터 안 Redis 한 대(`redis.yaml`), 비밀번호 없음 | 관리형 Redis(Cluster 모드 끔). 비밀번호는 매치메이커의 `REDIS_PASSWORD` 환경 변수로 |
| PostgreSQL | 클러스터 안 한 대(`postgres.yaml`), 비밀번호 없음 | 관리형 PostgreSQL. 접속 주소(`RECORD_DB`)는 Secret으로 |
| om-core | memory 모드 한 대. 다시 뜨면 대기 티켓을 잊는다(그 티켓은 조회할 때 대기 시간이 지나 `EXPIRED`) | redis 모드(`OM_REDIS_WRITE_HOST`, `OM_REDIS_READ_HOST`)로 바꿔 여러 대. GKE 단계에서 정한다 |
| 매치메이커 노출 | 클러스터 내부(ClusterIP). 직접 호출은 `kubectl port-forward` | 클러스터 내부. 외부 요청은 API 게이트웨이가 받음 |
| Quilkin 노출 | 노드의 7000 포트(`hostPort`) | UDP LoadBalancer |
| 이미지 | `minikube image build` (매치메이커, om-core, 게이트웨이, 전적 서비스), `minikube image load` (Lyra 서버) | Artifact Registry. Lyra 이미지는 반드시 비공개(EULA) |
| 클라이언트에 주는 접속 주소 (`publicHost`) | `127.0.0.1` | Quilkin 앞 LoadBalancer의 주소 |
| 게임 서버 노드 | minikube 노드 1개 | Spot VM 노드 풀 |
