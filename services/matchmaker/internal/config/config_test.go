package config

import (
	"fmt"
	"net/url"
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

// manifestObject는 테스트가 배포 매니페스트에서 보는 필드만 담는다.
// Service(spec.ports), Deployment(spec.template의 컨테이너), Fleet(spec.template의 게임 포트와, 한 겹 더 안쪽의 컨테이너), ConfigMap(data)을 한 모양으로 읽는다.
type manifestObject struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Data map[string]string `json:"data"`
	Spec struct {
		Ports []struct {
			Port       int `json:"port"`
			TargetPort any `json:"targetPort"` // 포트 이름(문자열)이나 번호
		} `json:"ports"`
		Template struct {
			Spec struct {
				Ports []struct {
					Name string `json:"name"`
				} `json:"ports"`
				Containers []manifestContainer `json:"containers"`
				Template   struct {
					Spec struct {
						Containers []manifestContainer `json:"containers"`
					} `json:"spec"`
				} `json:"template"`
			} `json:"spec"`
		} `json:"template"`
	} `json:"spec"`
}

type manifestContainer struct {
	Env []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"env"`
	Ports []struct {
		Name          string `json:"name"`
		ContainerPort int    `json:"containerPort"`
	} `json:"ports"`
}

// envValue는 컨테이너의 환경 변수 name의 값이다. 없으면 ""이다.
func envValue(objs []manifestObject, name string) string {
	for _, o := range objs {
		pod := o.Spec.Template.Spec
		for _, c := range slices.Concat(pod.Containers, pod.Template.Spec.Containers) {
			for _, e := range c.Env {
				if e.Name == name {
					return e.Value
				}
			}
		}
	}
	return ""
}

// readManifest는 deploy/chart/templates/<file>의 문서들을 읽는다.
// Helm을 거치지 않고 읽으므로 빈칸({{ .Values.x }})은 채워지지 않는다. 빈칸을 따옴표로 감싸 두어 문자열로 읽힌다.
func readManifest(t *testing.T, file string) []manifestObject {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "deploy", "chart", "templates", file))
	if err != nil {
		t.Fatal(err)
	}
	var objs []manifestObject
	for _, doc := range strings.Split(string(raw), "\n---\n") {
		var obj manifestObject
		if err := yaml.Unmarshal([]byte(doc), &obj); err != nil {
			t.Fatalf("parse %s: %v", file, err)
		}
		objs = append(objs, obj)
	}
	return objs
}

// serviceAddrs는 Service들이 여는 "이름:포트" 목록이다. 같은 네임스페이스에서는 이 주소로 접속한다.
func serviceAddrs(objs []manifestObject) []string {
	var addrs []string
	for _, o := range objs {
		if o.Kind != "Service" {
			continue
		}
		for _, p := range o.Spec.Ports {
			addrs = append(addrs, fmt.Sprintf("%s:%d", o.Metadata.Name, p.Port))
		}
	}
	return addrs
}

// targetContainerPort는 Service 포트 servicePort로 들어온 요청이 닿는 컨테이너 포트 번호다. 못 찾으면 0이다.
// targetPort가 이름이면 Deployment 컨테이너에서 같은 이름의 포트를 찾는다.
func targetContainerPort(objs []manifestObject, servicePort int) int {
	var target string
	for _, o := range objs {
		for _, p := range o.Spec.Ports {
			if o.Kind == "Service" && p.Port == servicePort {
				target = fmt.Sprint(p.TargetPort)
			}
		}
	}
	for _, o := range objs {
		for _, c := range o.Spec.Template.Spec.Containers {
			for _, p := range c.Ports {
				if p.Name == target || fmt.Sprint(p.ContainerPort) == target {
					return p.ContainerPort
				}
			}
		}
	}
	return 0
}

// loadDeployConfig는 매치메이커 매니페스트의 ConfigMap에 든 설정을 실제 로더로 읽는다.
func loadDeployConfig(t *testing.T) Config {
	t.Helper()
	var embedded string
	for _, o := range readManifest(t, "matchmaker.yaml") {
		if o.Kind == "ConfigMap" {
			embedded = o.Data["matchmaker.yaml"]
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
	return cfg
}

// 배포 매니페스트의 ConfigMap에 들어 있는 설정도 코드와 어긋나지 않게 검사한다.
func TestDeployManifestConfigIsValid(t *testing.T) {
	cfg := loadDeployConfig(t)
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
	cfg := loadDeployConfig(t)
	if got := serviceAddrs(readManifest(t, "redis.yaml")); !slices.Contains(got, cfg.Redis.Addr) {
		t.Errorf("redis services = %v, want %s (deploy ConfigMap redis.addr)", got, cfg.Redis.Addr)
	}
}

// 매치메이커와 om-core가 서로를 부르는 주소가 매니페스트의 Service와 맞는지 확인한다.
//   - 매치메이커 → om-core: openMatch.addr가 om-core.yaml의 Service여야 한다.
//   - om-core → 매치메이커 MMF: mmfHost의 호스트 이름과 mmfPort가 matchmaker.yaml의 Service여야 하고,
//     그 Service 포트가 MMF 서버가 듣는 컨테이너 포트(mmfPort)로 이어져야 한다.
func TestDeployOpenMatchAddressesMatchServices(t *testing.T) {
	cfg := loadDeployConfig(t)

	if got := serviceAddrs(readManifest(t, "om-core.yaml")); !slices.Contains(got, cfg.OpenMatch.Addr) {
		t.Errorf("om-core services = %v, want %s (deploy ConfigMap openMatch.addr)", got, cfg.OpenMatch.Addr)
	}

	u, err := url.Parse(cfg.OpenMatch.MMFHost)
	if err != nil {
		t.Fatal(err)
	}
	mm := readManifest(t, "matchmaker.yaml")
	want := fmt.Sprintf("%s:%d", u.Hostname(), cfg.OpenMatch.MMFPort)
	if got := serviceAddrs(mm); !slices.Contains(got, want) {
		t.Errorf("matchmaker services = %v, want %s (deploy ConfigMap openMatch.mmfHost, mmfPort)", got, want)
	}
	if got := targetContainerPort(mm, cfg.OpenMatch.MMFPort); got != cfg.OpenMatch.MMFPort {
		t.Errorf("matchmaker service port %d reaches container port %d, want %d (the MMF server port)",
			cfg.OpenMatch.MMFPort, got, cfg.OpenMatch.MMFPort)
	}
}

// 매치메이커가 할당할 때 고르는 Fleet 이름과 읽는 포트 이름이 Fleet 매니페스트와 맞는지 확인한다.
// 어긋나면 서버가 떠 있어도 "빈 서버 없음"이 되거나 접속할 포트를 찾지 못한다.
func TestDeployFleetMatchesConfig(t *testing.T) {
	cfg := loadDeployConfig(t)
	fleet := readManifest(t, "lyra-fleet.yaml")[0]

	if got := cfg.Matchmaking.GameModes["elimination"].FleetSelector["agones.dev/fleet"]; got != fleet.Metadata.Name {
		t.Errorf("elimination fleetSelector = %q, want the fleet name %q", got, fleet.Metadata.Name)
	}
	ports := fleet.Spec.Template.Spec.Ports
	if len(ports) != 1 || ports[0].Name != cfg.Allocation.PortName {
		t.Errorf("fleet ports = %v, want one named %q (deploy ConfigMap allocation.portName)", ports, cfg.Allocation.PortName)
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

// 게이트웨이 매니페스트의 매치메이커 주소가 매치메이커 Service의 gRPC 포트와 맞는지 확인한다.
func TestGatewayManifestPointsToMatchmaker(t *testing.T) {
	addr := envValue(readManifest(t, "gateway.yaml"), "MATCHMAKER_ADDR")
	matchmaker := readManifest(t, "matchmaker.yaml")
	if !slices.Contains(serviceAddrs(matchmaker), addr) {
		t.Fatalf("MATCHMAKER_ADDR = %q, want one of %v", addr, serviceAddrs(matchmaker))
	}
	_, port, _ := strings.Cut(addr, ":")
	if got, want := port, strings.TrimPrefix(loadDeployConfig(t).GRPCAddr, ":"); got != want {
		t.Errorf("MATCHMAKER_ADDR port = %s, matchmaker grpcAddr port = %s", got, want)
	}
}

// 게이트웨이와 데디서버가 부르는 전적 서비스 주소, 전적 서비스가 접속하는 DB 주소가 매니페스트의 Service와 맞는지 확인한다.
// 데디서버의 주소가 틀리면 매치는 정상으로 끝나고 결과만 사라져서 알아차리기 어렵다.
func TestDeployRecordAddressesMatchServices(t *testing.T) {
	for _, c := range []struct{ file, env, service, port string }{
		{"gateway.yaml", "RECORD_ADDR", "record.yaml", "grpc"},
		{"lyra-fleet.yaml", "RECORD_URL", "record.yaml", "http"},
		{"record.yaml", "RECORD_DB", "postgres.yaml", "postgres"},
	} {
		addr := envValue(readManifest(t, c.file), c.env)
		if u, err := url.Parse(addr); err == nil && u.Host != "" {
			addr = u.Host // http://record:8082 → record:8082
		}
		var want string
		for _, o := range readManifest(t, c.service) {
			for _, p := range o.Spec.Ports {
				if p.TargetPort == c.port {
					want = fmt.Sprintf("%s:%d", o.Metadata.Name, p.Port)
				}
			}
		}
		if want == "" || addr != want {
			t.Errorf("%s: %s points to %q, want %q (the %s port of %s)", c.file, c.env, addr, want, c.port, c.service)
		}
	}
}
