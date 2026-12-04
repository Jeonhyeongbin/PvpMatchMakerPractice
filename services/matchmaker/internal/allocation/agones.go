package allocation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// GameServerAllocation 리소스. Agones Go 패키지 전체를 끌어오지 않으려고 동적 클라이언트로 다룬다.
var gameServerAllocations = schema.GroupVersionResource{
	Group:    "allocation.agones.dev",
	Version:  "v1",
	Resource: "gameserverallocations",
}

// Agones는 Kubernetes API에 GameServerAllocation을 만들어 Agones에 게임 서버를 요청한다.
// 필요한 RBAC: allocation.agones.dev / gameserverallocations / create
type Agones struct {
	Client    dynamic.Interface
	Namespace string
	// GameServer 포트 중 클라이언트에 알려줄 포트 이름. 없으면 첫 번째 포트를 쓴다.
	PortName string
	Log      *slog.Logger
}

// NewKubernetesClient는 클러스터 안에서는 ServiceAccount 토큰을, 밖에서는 KUBECONFIG(~/.kube/config)를 쓴다.
func NewKubernetesClient() (dynamic.Interface, error) {
	cfg, err := rest.InClusterConfig()
	if errors.Is(err, rest.ErrNotInCluster) {
		cfg, err = clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
			clientcmd.NewDefaultClientConfigLoadingRules(), &clientcmd.ConfigOverrides{}).ClientConfig()
	}
	if err != nil {
		return nil, fmt.Errorf("load kubernetes config: %w", err)
	}
	return dynamic.NewForConfig(cfg)
}

func (a *Agones) Allocate(ctx context.Context, req Request) (GameServer, error) {
	res, err := a.Client.Resource(gameServerAllocations).Namespace(a.Namespace).
		Create(ctx, BuildAllocation(req), metav1.CreateOptions{})
	if err != nil {
		return GameServer{}, fmt.Errorf("create GameServerAllocation: %w", err)
	}

	gs, err := ParseAllocation(res.Object, a.PortName)
	if err == nil && a.Log != nil {
		a.Log.Info("allocated game server",
			"game_server", gs.Name, "address", gs.Address, "port", gs.Port, "node", gs.NodeName, "match_id", req.MatchID)
	}
	return gs, err
}

// BuildAllocation은 GameServerAllocation 리소스 본문을 만든다.
// spec.metadata의 라벨·어노테이션은 할당된 GameServer에 그대로 붙는다.
func BuildAllocation(req Request) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": gameServerAllocations.GroupVersion().String(),
		"kind":       "GameServerAllocation",
		"spec": map[string]any{
			"selectors": []any{
				map[string]any{"matchLabels": toAnyMap(req.Selector)},
			},
			"metadata": map[string]any{
				"labels":      toAnyMap(req.Labels),
				"annotations": toAnyMap(req.Annotations),
			},
		},
	}}
}

// ParseAllocation은 GameServerAllocation 응답의 status를 해석한다.
//   - Allocated: 게임 서버 정보를 돌려준다.
//   - UnAllocated: ErrNoCapacity
//   - Contention, 알 수 없는 상태, 필드 누락: 재시도할 수 있는 오류
func ParseAllocation(obj map[string]any, portName string) (GameServer, error) {
	state, _, _ := unstructured.NestedString(obj, "status", "state")
	switch state {
	case "Allocated":
	case "UnAllocated":
		return GameServer{}, ErrNoCapacity
	case "Contention":
		return GameServer{}, errors.New("allocation contention")
	case "":
		return GameServer{}, errors.New("allocation response has no status.state")
	default:
		return GameServer{}, fmt.Errorf("unknown allocation state %q", state)
	}

	name, _, _ := unstructured.NestedString(obj, "status", "gameServerName")
	address, _, _ := unstructured.NestedString(obj, "status", "address")
	node, _, _ := unstructured.NestedString(obj, "status", "nodeName")
	ports, _, _ := unstructured.NestedSlice(obj, "status", "ports")
	port, ok := selectPort(ports, portName)
	if name == "" || address == "" || !ok {
		return GameServer{}, errors.New("allocated response is missing gameServerName, address or ports")
	}
	return GameServer{Name: name, Address: address, Port: port, NodeName: node}, nil
}

func selectPort(ports []any, portName string) (int, bool) {
	first, firstOK := 0, false
	for i, p := range ports {
		m, ok := p.(map[string]any)
		if !ok {
			continue
		}
		port, ok := toInt(m["port"])
		if !ok {
			continue
		}
		if m["name"] == portName {
			return port, true
		}
		if i == 0 {
			first, firstOK = port, true
		}
	}
	return first, firstOK
}

// toInt는 동적 클라이언트(int64)와 encoding/json(float64)이 숫자를 다르게 디코딩하는 것을 흡수한다.
func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case int:
		return n, true
	}
	return 0, false
}

func toAnyMap(m map[string]string) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
