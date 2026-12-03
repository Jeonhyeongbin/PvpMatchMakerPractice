# Lyra on Agones

UE5 Lyra 데디서버를 **Agones**로 운영하고, **Quilkin** 프록시로 라우팅하며, **.NET** 매치메이커로 매칭하는 멀티플레이 게임 서버 인프라 포트폴리오.

- 매치메이커가 플레이어를 모아 Agones에 게임 서버를 할당받는다.
- 클라이언트는 게임 서버의 실제 IP를 모른 채 Quilkin 프록시에 접속하고, 패킷 끝의 토큰으로 자기 서버에 연결된다.
- Fleet이 수요에 따라 서버를 늘리고 줄인다.

자세한 구조와 흐름은 [docs/architecture.md](docs/architecture.md)를 참고.

## 기술 스택

| 영역 | 기술 |
|---|---|
| 게임 서버 / 클라이언트 | Unreal Engine 5 (소스 빌드), Lyra Starter Game, C++ |
| 매치메이커 | .NET 10, ASP.NET Core Minimal API, KubernetesClient, prometheus-net, xUnit |
| 오케스트레이션 | Kubernetes (minikube, GKE), Agones |
| 네트워크 | Quilkin (UDP 프록시, 토큰 라우팅) |
| 관측 | Prometheus, Grafana |
| 인프라 | Docker, Terraform (예정) |

## 저장소 구성

```
.
├─ matchmaker/      .NET 매치메이커 (API, 매칭 엔진, Agones 할당, 테스트)
├─ unreal/          Lyra용 UE 플러그인과 패치 (Lyra 원본은 포함하지 않음)
├─ docker/          Lyra 데디서버 이미지
├─ deploy/          Kubernetes 매니페스트, Quilkin 설정, Terraform
└─ docs/            아키텍처 문서
```

## 진행 상황

| 단계 | 내용 | 상태 |
|---|---|---|
| 0 | .NET 매치메이커 (티켓, 매칭, Agones 할당, Direct/Quilkin 라우팅) | ✅ 완료 (테스트 32개) |
| A | Lyra 클라이언트가 데디서버에 접속 (에디터 바이너리, `open`) | ⬜ |
| A+ | 매치메이커(Fake 모드)가 준 주소로 수동 접속 | ⬜ |
| B | 클라이언트 플러그인: 매치메이커 호출과 자동 접속 | ⬜ 뼈대만 |
| C | 서버 플러그인: Agones 생명주기 (로컬 SDK 서버로 확인) | ⬜ 뼈대만 |
| D | minikube: Linux 서버 이미지, Fleet, 매치메이커 Agones 모드 | ⬜ |
| E | Quilkin 프록시와 클라이언트 토큰 패킷 핸들러 | ⬜ |
| F | FleetAutoscaler, Grafana 대시보드, 할당 부하 테스트 | ⬜ |
| G | GKE 배포 (Terraform, Spot 노드 풀) | ⬜ |

## 빠른 시작 (매치메이커)

```powershell
dotnet test matchmaker
```
```powershell
dotnet run --project matchmaker/src/Matchmaker.Api
```

API와 설정은 [matchmaker/README.md](matchmaker/README.md), UE 플러그인 적용 방법은 [unreal/README.md](unreal/README.md)를 참고.

## 라이선스와 Lyra

- Lyra Starter Game과 Unreal Engine은 Epic Games의 Unreal Engine EULA를 따르며 이 저장소에 포함하지 않는다.
- 이 저장소의 코드는 Lyra 위에 얹는 플러그인과 인프라 코드만 담고 있다. 재현하려면 Fab에서 같은 버전의 Lyra를 받아 [unreal/README.md](unreal/README.md)의 순서대로 적용한다.
