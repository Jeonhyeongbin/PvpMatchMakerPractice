package allocation

import (
	"encoding/json"
	"errors"
	"testing"
)

func parseJSON(t *testing.T, s string) map[string]any {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal([]byte(s), &obj); err != nil {
		t.Fatal(err)
	}
	return obj
}

func TestParseAllocatedResponsePicksNamedPort(t *testing.T) {
	obj := parseJSON(t, `{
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

	gs, err := ParseAllocation(obj, "default")

	if err != nil {
		t.Fatal(err)
	}
	want := GameServer{Name: "lyra-elimination-abcde-xyz12", Address: "34.64.10.20", Port: 7042, NodeName: "gke-pool-1"}
	if gs != want {
		t.Errorf("game server = %+v, want %+v", gs, want)
	}
}

func TestParseFallsBackToFirstPortWhenNameNotFound(t *testing.T) {
	obj := parseJSON(t, `{"status": {"state": "Allocated", "gameServerName": "gs", "address": "1.2.3.4",
	  "ports": [{"name": "gameport", "port": 7001}]}}`)

	gs, err := ParseAllocation(obj, "default")

	if err != nil || gs.Port != 7001 {
		t.Errorf("port = %d (err %v), want 7001", gs.Port, err)
	}
}

func TestParseUnAllocatedMeansNoCapacity(t *testing.T) {
	_, err := ParseAllocation(parseJSON(t, `{"status": {"state": "UnAllocated"}}`), "default")
	if !errors.Is(err, ErrNoCapacity) {
		t.Errorf("err = %v, want ErrNoCapacity", err)
	}
}

func TestParseContentionOrMalformedIsRetryableError(t *testing.T) {
	cases := map[string]string{
		"contention":      `{"status": {"state": "Contention"}}`,
		"missing address": `{"status": {"state": "Allocated", "gameServerName": "gs"}}`,
		"no status":       `{"spec": {}}`,
		"unknown state":   `{"status": {"state": "Weird"}}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseAllocation(parseJSON(t, body), "default")
			if err == nil || errors.Is(err, ErrNoCapacity) {
				t.Errorf("err = %v, want a retryable (non-NoCapacity) error", err)
			}
		})
	}
}

func TestBuildAllocationMatchesGameServerAllocationSchema(t *testing.T) {
	obj := BuildAllocation(Request{
		MatchID:     "m1",
		GameMode:    "elimination",
		Selector:    map[string]string{"agones.dev/fleet": "lyra-elimination"},
		Labels:      map[string]string{"matchmaker/match-id": "m1"},
		Annotations: map[string]string{"quilkin.dev/tokens": "dG9rZW4x,dG9rZW4y"},
	})

	// JSON으로 바꿔 Kubernetes API가 받을 모양 그대로 확인한다.
	raw, err := json.Marshal(obj.Object)
	if err != nil {
		t.Fatal(err)
	}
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
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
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

func TestFakeAllocatorRespectsCapacity(t *testing.T) {
	f := &Fake{Address: "127.0.0.1", Port: 7777, Capacity: 1}
	if _, err := f.Allocate(t.Context(), Request{GameMode: "duel"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Allocate(t.Context(), Request{GameMode: "duel"}); !errors.Is(err, ErrNoCapacity) {
		t.Errorf("second allocation err = %v, want ErrNoCapacity", err)
	}
}
