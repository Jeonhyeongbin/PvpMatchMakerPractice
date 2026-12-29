package allocation

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	agonesv1 "agones.dev/agones/pkg/apis/agones/v1"
	allocationv1 "agones.dev/agones/pkg/apis/allocation/v1"
	"agones.dev/agones/pkg/client/clientset/versioned"
	"k8s.io/client-go/rest"
)

// newAgones는 handler를 Kubernetes API 서버로 쓰는 할당기를 만든다. 실제 HTTP 요청과 응답까지 확인한다.
func newAgones(t *testing.T, handler http.HandlerFunc) *Agones {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	client, err := versioned.NewForConfig(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return &Agones{Client: client, Namespace: "games", PortName: "default"}
}

func TestAllocateSendsGameServerAllocation(t *testing.T) {
	var method, path string
	var got struct {
		APIVersion string `json:"apiVersion"`
		Kind       string `json:"kind"`
		Spec       struct {
			Selectors []struct {
				MatchLabels map[string]string `json:"matchLabels"`
			} `json:"selectors"`
			Metadata struct {
				Labels      map[string]string `json:"labels"`
				Annotations map[string]string `json:"annotations"`
			} `json:"metadata"`
		} `json:"spec"`
	}
	a := newAgones(t, func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{
		  "apiVersion": "allocation.agones.dev/v1",
		  "kind": "GameServerAllocation",
		  "status": {
		    "state": "Allocated",
		    "gameServerName": "lyra-elimination-abcde-xyz12",
		    "address": "34.64.10.20",
		    "nodeName": "gke-pool-1",
		    "ports": [
		      { "name": "metrics", "port": 7100 },
		      { "name": "default", "port": 7042 }
		    ]
		  }
		}`)
	})

	gs, err := a.Allocate(t.Context(), Request{
		MatchID:     "m1",
		GameMode:    "elimination",
		Selector:    map[string]string{"agones.dev/fleet": "lyra-elimination"},
		Labels:      map[string]string{"matchmaker/match-id": "m1"},
		Annotations: map[string]string{"quilkin.dev/tokens": "dG9rZW4x,dG9rZW4y"},
	})

	if err != nil {
		t.Fatal(err)
	}
	want := GameServer{Name: "lyra-elimination-abcde-xyz12", Address: "34.64.10.20", Port: 7042, NodeName: "gke-pool-1"}
	if gs != want {
		t.Errorf("game server = %+v, want %+v", gs, want)
	}
	if method != http.MethodPost || path != "/apis/allocation.agones.dev/v1/namespaces/games/gameserverallocations" {
		t.Errorf("request = %s %s", method, path)
	}
	if got.APIVersion != "allocation.agones.dev/v1" || got.Kind != "GameServerAllocation" {
		t.Errorf("type = %s/%s", got.APIVersion, got.Kind)
	}
	if len(got.Spec.Selectors) != 1 || got.Spec.Selectors[0].MatchLabels["agones.dev/fleet"] != "lyra-elimination" {
		t.Errorf("selectors = %+v", got.Spec.Selectors)
	}
	if got.Spec.Metadata.Labels["matchmaker/match-id"] != "m1" {
		t.Errorf("labels = %v", got.Spec.Metadata.Labels)
	}
	if got.Spec.Metadata.Annotations["quilkin.dev/tokens"] != "dG9rZW4x,dG9rZW4y" {
		t.Errorf("annotations = %v", got.Spec.Metadata.Annotations)
	}
}

func TestAllocateAPIErrorIsRetryable(t *testing.T) {
	a := newAgones(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "forbidden", http.StatusForbidden)
	})

	_, err := a.Allocate(t.Context(), Request{MatchID: "m1"})

	if err == nil || errors.Is(err, ErrNoCapacity) {
		t.Errorf("err = %v, want a retryable (non-NoCapacity) error", err)
	}
}

func TestParseFallsBackToFirstPortWhenNameNotFound(t *testing.T) {
	gs, err := ParseAllocation(allocationv1.GameServerAllocationStatus{
		State:          allocationv1.GameServerAllocationAllocated,
		GameServerName: "gs",
		Address:        "1.2.3.4",
		Ports:          []agonesv1.GameServerStatusPort{{Name: "gameport", Port: 7001}},
	}, "default")

	if err != nil || gs.Port != 7001 {
		t.Errorf("port = %d (err %v), want 7001", gs.Port, err)
	}
}

func TestParseUnAllocatedMeansNoCapacity(t *testing.T) {
	_, err := ParseAllocation(allocationv1.GameServerAllocationStatus{State: allocationv1.GameServerAllocationUnAllocated}, "default")
	if !errors.Is(err, ErrNoCapacity) {
		t.Errorf("err = %v, want ErrNoCapacity", err)
	}
}

func TestParseContentionOrMalformedIsRetryableError(t *testing.T) {
	cases := map[string]allocationv1.GameServerAllocationStatus{
		"contention":      {State: allocationv1.GameServerAllocationContention},
		"missing address": {State: allocationv1.GameServerAllocationAllocated, GameServerName: "gs"},
		"no status":       {},
		"unknown state":   {State: "Weird"},
	}
	for name, status := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseAllocation(status, "default")
			if err == nil || errors.Is(err, ErrNoCapacity) {
				t.Errorf("err = %v, want a retryable (non-NoCapacity) error", err)
			}
		})
	}
}

func TestFakeAllocatorRespectsCapacity(t *testing.T) {
	f := &Fake{Address: "127.0.0.1", Port: 7777, Capacity: 1}
	if _, err := f.Allocate(t.Context(), Request{GameMode: "duel"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Allocate(t.Context(), Request{GameMode: "duel"}); !errors.Is(err, ErrNoCapacity) {
		t.Errorf("second allocation err = %v, want ErrNoCapacity", err)
	}
}
