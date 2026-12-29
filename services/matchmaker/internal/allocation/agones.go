package allocation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"agones.dev/agones/pkg/apis"
	agonesv1 "agones.dev/agones/pkg/apis/agones/v1"
	allocationv1 "agones.dev/agones/pkg/apis/allocation/v1"
	"agones.dev/agones/pkg/client/clientset/versioned"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// Agones는 Kubernetes API에 GameServerAllocation을 만들어 Agones에 게임 서버를 요청한다.
// 필요한 RBAC: allocation.agones.dev / gameserverallocations / create
type Agones struct {
	Client    versioned.Interface
	Namespace string
	// GameServer 포트 중 클라이언트에 알려줄 포트 이름. 없으면 첫 번째 포트를 쓴다.
	PortName string
	Log      *slog.Logger
}

// NewAgonesClient는 클러스터 안에서는 ServiceAccount 토큰을, 밖에서는 KUBECONFIG(~/.kube/config)를 쓴다.
func NewAgonesClient() (versioned.Interface, error) {
	cfg, err := rest.InClusterConfig()
	if errors.Is(err, rest.ErrNotInCluster) {
		cfg, err = clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
			clientcmd.NewDefaultClientConfigLoadingRules(), &clientcmd.ConfigOverrides{}).ClientConfig()
	}
	if err != nil {
		return nil, fmt.Errorf("load kubernetes config: %w", err)
	}
	return versioned.NewForConfig(cfg)
}

func (a *Agones) Allocate(ctx context.Context, req Request) (GameServer, error) {
	res, err := a.Client.AllocationV1().GameServerAllocations(a.Namespace).
		Create(ctx, BuildAllocation(req), metav1.CreateOptions{})
	if err != nil {
		return GameServer{}, fmt.Errorf("create GameServerAllocation: %w", err)
	}

	gs, err := ParseAllocation(res.Status, a.PortName)
	if err == nil && a.Log != nil {
		a.Log.Info("allocated game server",
			"game_server", gs.Name, "address", gs.Address, "port", gs.Port, "node", gs.NodeName, "match_id", req.MatchID)
	}
	return gs, err
}

// BuildAllocation은 GameServerAllocation 리소스 본문을 만든다.
// MetaPatch의 라벨·어노테이션은 할당된 GameServer에 그대로 붙는다.
func BuildAllocation(req Request) *allocationv1.GameServerAllocation {
	return &allocationv1.GameServerAllocation{
		Spec: allocationv1.GameServerAllocationSpec{
			Selectors: []allocationv1.GameServerSelector{
				{LabelSelector: metav1.LabelSelector{MatchLabels: req.Selector}},
			},
			// 서버가 많이 떠 있는 노드부터 채운다(Agones의 기본값).
			Scheduling: apis.Packed,
			MetaPatch: allocationv1.MetaPatch{
				Labels:      req.Labels,
				Annotations: req.Annotations,
			},
		},
	}
}

// ParseAllocation은 GameServerAllocation 응답의 status를 해석한다.
//   - Allocated: 게임 서버 정보를 돌려준다.
//   - UnAllocated: ErrNoCapacity
//   - Contention, 알 수 없는 상태, 필드 누락: 재시도할 수 있는 오류
func ParseAllocation(status allocationv1.GameServerAllocationStatus, portName string) (GameServer, error) {
	switch status.State {
	case allocationv1.GameServerAllocationAllocated:
	case allocationv1.GameServerAllocationUnAllocated:
		return GameServer{}, ErrNoCapacity
	case allocationv1.GameServerAllocationContention:
		return GameServer{}, errors.New("allocation contention")
	default:
		return GameServer{}, fmt.Errorf("unknown allocation state %q", status.State)
	}

	port, ok := selectPort(status.Ports, portName)
	if status.GameServerName == "" || status.Address == "" || !ok {
		return GameServer{}, errors.New("allocated response is missing gameServerName, address or ports")
	}
	return GameServer{Name: status.GameServerName, Address: status.Address, Port: port, NodeName: status.NodeName}, nil
}

func selectPort(ports []agonesv1.GameServerStatusPort, portName string) (int, bool) {
	for _, p := range ports {
		if p.Name == portName {
			return int(p.Port), true
		}
	}
	if len(ports) > 0 {
		return int(ports[0].Port), true
	}
	return 0, false
}
