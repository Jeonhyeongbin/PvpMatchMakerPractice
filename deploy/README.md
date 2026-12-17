# 배포

Kubernetes(minikube / GKE)에 올리는 매니페스트와 인프라 코드.

| 경로 | 내용 | 상태 |
|---|---|---|
| `k8s/redis.yaml` | 매치메이커의 티켓 상태 저장소(대기열은 om-core). Redis 한 대 Deployment(디스크 저장 없음), Service(ClusterIP) | 작성됨 |
| `k8s/matchmaker.yaml` | 매치메이커(Go) Deployment, Service(ClusterIP), RBAC(할당 권한만), ConfigMap. `redis.yaml`을 먼저 적용한다 | 작성됨 |
| `k8s/lyra-fleet.yaml` | Lyra 데디서버 Fleet (모드별 `agones.dev/fleet` 라벨) | D단계 |
| `k8s/lyra-fleetautoscaler.yaml` | Buffer 정책 FleetAutoscaler | D단계 |
| `quilkin/` | Quilkin 프록시와 관리 서버(Agones 프로바이더), 필터 설정 | E단계 |
| `monitoring/` | Prometheus, Grafana 대시보드 | 이후 |
| `terraform/gke/` | GKE 클러스터, 노드 풀(Spot), 방화벽, Artifact Registry | GKE 단계 |

## 환경별 값

같은 매니페스트를 minikube와 GKE에서 함께 쓰고, 달라지는 값만 나눈다.

| 항목 | minikube | GKE |
|---|---|---|
| Redis | 클러스터 안 Redis 한 대(`redis.yaml`), 비밀번호 없음 | 관리형 Redis(Cluster 모드 끔). 비밀번호는 매치메이커의 `REDIS_PASSWORD` 환경 변수로 |
| 매치메이커 노출 | 클러스터 내부(ClusterIP). 직접 호출은 `kubectl port-forward` | 클러스터 내부. 외부 요청은 API 게이트웨이가 받음 |
| Quilkin 노출 | NodePort | UDP LoadBalancer |
| 이미지 | `minikube image build` | Artifact Registry |
| 게임 서버 노드 | minikube 노드 1개 | Spot VM 노드 풀 |
