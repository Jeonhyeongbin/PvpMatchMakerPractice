package routing

import (
	"testing"

	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/allocation"
)

func TestDirectEndpoint(t *testing.T) {
	gs := allocation.GameServer{Name: "gs", Address: "192.168.49.2", Port: 7003}
	cases := map[string]struct {
		router Direct
		want   Endpoint
	}{
		"node address by default":        {Direct{}, Endpoint{Host: "192.168.49.2", Port: 7003}},
		"public host replaces only host": {Direct{PublicHost: "127.0.0.1"}, Endpoint{Host: "127.0.0.1", Port: 7003}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := tc.router.Endpoint(gs, "ticket", Match{}); got != tc.want {
				t.Errorf("endpoint = %+v, want %+v", got, tc.want)
			}
		})
	}
}
