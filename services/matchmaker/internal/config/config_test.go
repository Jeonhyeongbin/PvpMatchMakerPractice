package config

import (
	"os"
	"path/filepath"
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
		"sub-second ticket retention": {
			yaml:    "matchmaking:\n  ticketRetention: 500ms\n  gameModes:\n    duel: {minPlayers: 2, maxPlayers: 2, maxWait: 5s}\n",
			wantErr: "ticketRetention must be at least 1s",
		},
		"empty redis addr": {
			yaml:    "matchmaking:\n  gameModes:\n    duel: {minPlayers: 2, maxPlayers: 2, maxWait: 5s}\nredis:\n  addr: \"\"\n",
			wantErr: "redis.addr is required",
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
