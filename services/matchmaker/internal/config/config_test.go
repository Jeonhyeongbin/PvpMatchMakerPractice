package config

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

func TestLoadShippedConfig(t *testing.T) {
	cfg, err := Load(filepath.Join("..", "..", "config", "matchmaker.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	opts := cfg.MatchmakingOptions()
	if opts.TickInterval != 500*time.Millisecond {
		t.Errorf("tickInterval = %v", opts.TickInterval)
	}
	elim, ok := opts.GameModes["elimination"]
	if !ok || elim.MaxWait != 20*time.Second || elim.FleetSelector["agones.dev/fleet"] != "lyra-elimination" {
		t.Errorf("elimination = %+v", elim)
	}
	want := OpenMatchConfig{Addr: "127.0.0.1:50581", MMFHost: "http://127.0.0.1", MMFPort: 50502}
	if cfg.OpenMatch != want {
		t.Errorf("openMatch = %+v, want %+v", cfg.OpenMatch, want)
	}
}

// 배포 매니페스트의 ConfigMap에 들어 있는 설정도 코드와 어긋나지 않게 검사한다.
func TestDeployManifestConfigIsValid(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "deploy", "k8s", "matchmaker.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var embedded string
	for _, doc := range strings.Split(string(raw), "\n---\n") {
		var obj struct {
			Kind string            `json:"kind"`
			Data map[string]string `json:"data"`
		}
		if err := yaml.Unmarshal([]byte(doc), &obj); err != nil {
			t.Fatalf("parse manifest: %v", err)
		}
		if obj.Kind == "ConfigMap" {
			embedded = obj.Data["matchmaker.yaml"]
		}
	}
	if embedded == "" {
		t.Fatal("ConfigMap with matchmaker.yaml not found")
	}

	path := filepath.Join(t.TempDir(), "matchmaker.yaml")
	if err := os.WriteFile(path, []byte(embedded), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Allocation.Mode != AllocatorAgones {
		t.Errorf("deployed allocation mode = %q, want agones", cfg.Allocation.Mode)
	}
	// 기본값(127.0.0.1)은 컨테이너 자신을 가리켜서 클러스터 안의 Redis에 닿지 않는다.
	if cfg.Redis.Addr == Default().Redis.Addr {
		t.Errorf("deployed redis.addr = %q, want the in-cluster Redis service", cfg.Redis.Addr)
	}
}

// 매치메이커가 접속하는 Redis Service가 매니페스트에 있는지 확인한다.
func TestDeployRedisManifestMatchesConfig(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "deploy", "k8s", "redis.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var services []string
	for _, doc := range strings.Split(string(raw), "\n---\n") {
		var obj struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Spec struct {
				Ports []struct {
					Port int `json:"port"`
				} `json:"ports"`
			} `json:"spec"`
		}
		if err := yaml.Unmarshal([]byte(doc), &obj); err != nil {
			t.Fatalf("parse manifest: %v", err)
		}
		if obj.Kind == "Service" {
			for _, p := range obj.Spec.Ports {
				services = append(services, fmt.Sprintf("%s:%d", obj.Metadata.Name, p.Port))
			}
		}
	}
	if !slices.Contains(services, "redis:6379") {
		t.Errorf("redis services = %v, want redis:6379 (deploy ConfigMap redis.addr)", services)
	}
}

func TestLoadRejectsInvalidConfig(t *testing.T) {
	cases := map[string]struct{ yaml, wantErr string }{
		"no game modes": {
			yaml:    "allocation:\n  mode: fake\n",
			wantErr: "at least one game mode",
		},
		"quilkin without host": {
			yaml:    "matchmaking:\n  gameModes:\n    duel: {minPlayers: 2, maxPlayers: 2, maxWait: 5s}\nrouting:\n  mode: quilkin\n",
			wantErr: "publicHost is required",
		},
		"max below min": {
			yaml:    "matchmaking:\n  gameModes:\n    duel: {minPlayers: 4, maxPlayers: 2, maxWait: 5s}\n",
			wantErr: "maxPlayers >= minPlayers",
		},
		"unknown field": {
			yaml:    "matchmaking:\n  tickIntervalMs: 500\n",
			wantErr: "unknown field",
		},
		"negative idle timeout": {
			yaml:    "matchmaking:\n  idleTimeout: -1s\n  gameModes:\n    duel: {minPlayers: 2, maxPlayers: 2, maxWait: 5s}\n",
			wantErr: "idleTimeout must not be negative",
		},
		"zero allocation timeout": {
			yaml:    "matchmaking:\n  allocationTimeout: 0s\n  gameModes:\n    duel: {minPlayers: 2, maxPlayers: 2, maxWait: 5s}\n",
			wantErr: "allocationTimeout must be positive",
		},
		"zero match timeout": {
			yaml:    "matchmaking:\n  matchTimeout: 0s\n  gameModes:\n    duel: {minPlayers: 2, maxPlayers: 2, maxWait: 5s}\n",
			wantErr: "matchTimeout must be positive",
		},
		"sub-second ticket retention": {
			yaml:    "matchmaking:\n  ticketRetention: 500ms\n  gameModes:\n    duel: {minPlayers: 2, maxPlayers: 2, maxWait: 5s}\n",
			wantErr: "ticketRetention must be at least 1s",
		},
		"empty redis addr": {
			yaml:    "matchmaking:\n  gameModes:\n    duel: {minPlayers: 2, maxPlayers: 2, maxWait: 5s}\nredis:\n  addr: \"\"\n",
			wantErr: "redis.addr is required",
		},
		"empty om-core addr": {
			yaml:    "matchmaking:\n  gameModes:\n    duel: {minPlayers: 2, maxPlayers: 2, maxWait: 5s}\nopenMatch:\n  addr: \"\"\n",
			wantErr: "openMatch.addr is required",
		},
		"mmf host without scheme": {
			yaml:    "matchmaking:\n  gameModes:\n    duel: {minPlayers: 2, maxPlayers: 2, maxWait: 5s}\nopenMatch:\n  mmfHost: 127.0.0.1\n",
			wantErr: "openMatch.mmfHost must be a URL",
		},
		"mmf port out of range": {
			yaml:    "matchmaking:\n  gameModes:\n    duel: {minPlayers: 2, maxPlayers: 2, maxWait: 5s}\nopenMatch:\n  mmfPort: 0\n",
			wantErr: "openMatch.mmfPort must be between 1 and 65535",
		},
		"numeric duration": {
			yaml:    "matchmaking:\n  tickInterval: 500\n",
			wantErr: "duration must be a string",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(c.yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("err = %v, want it to contain %q", err, c.wantErr)
			}
		})
	}
}
