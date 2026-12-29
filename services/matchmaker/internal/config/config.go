// Package config는 매치메이커 YAML 설정을 읽고 검증한다.
// Kubernetes에서는 ConfigMap을 파일로 마운트해 쓴다.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/matchmaking"
)

type Config struct {
	// gRPC 서버 주소.
	GRPCAddr string `json:"grpcAddr"`
	// /healthz, /metrics를 여는 HTTP 주소.
	HTTPAddr    string            `json:"httpAddr"`
	Matchmaking MatchmakingConfig `json:"matchmaking"`
	Redis       RedisConfig       `json:"redis"`
	OpenMatch   OpenMatchConfig   `json:"openMatch"`
	Allocation  AllocationConfig  `json:"allocation"`
	Routing     RoutingConfig     `json:"routing"`
}

// RedisConfig는 티켓 상태를 두는 Redis 연결 설정이다.
// 비밀번호는 파일에 적지 않고 환경 변수 REDIS_PASSWORD로 받는다.
type RedisConfig struct {
	Addr string `json:"addr"`
	DB   int    `json:"db"`
}

// OpenMatchConfig는 Open Match 2(om-core) 설정이다.
// 매치메이커가 om-core를 부르고(Addr), om-core가 매치메이커의 MMF 서버를 부른다(MMFHost:MMFPort).
type OpenMatchConfig struct {
	// om-core gRPC 주소.
	Addr string `json:"addr"`
	// om-core가 MMF에 접속할 호스트. om-core가 URL로 읽으므로 스킴(http://)을 붙여 적는다.
	MMFHost string `json:"mmfHost"`
	// MMF gRPC 서버 포트. 매치메이커는 이 포트로 MMF 서버를 열고, om-core도 이 포트로 접속한다.
	MMFPort int `json:"mmfPort"`
}

type MatchmakingConfig struct {
	TickInterval Duration `json:"tickInterval"`
	QueueTimeout Duration `json:"queueTimeout"`
	IdleTimeout  Duration `json:"idleTimeout"`
	// 끝난 티켓을 조회용으로 보관하는 시간. Redis EXPIRE로 지우므로 1초 단위다.
	TicketRetention   Duration                  `json:"ticketRetention"`
	AllocationTimeout Duration                  `json:"allocationTimeout"`
	MatchTimeout      Duration                  `json:"matchTimeout"`
	NoCapacityBackoff Duration                  `json:"noCapacityBackoff"`
	GameModes         map[string]GameModeConfig `json:"gameModes"`
}

type GameModeConfig struct {
	MinPlayers    int               `json:"minPlayers"`
	MaxPlayers    int               `json:"maxPlayers"`
	MaxWait       Duration          `json:"maxWait"`
	FleetSelector map[string]string `json:"fleetSelector"`
}

type AllocatorMode string

const (
	// AllocatorFake는 Kubernetes 없이 고정 주소를 돌려준다. 로컬 개발·테스트용.
	AllocatorFake AllocatorMode = "fake"
	// AllocatorAgones는 Kubernetes API로 GameServerAllocation을 만든다.
	AllocatorAgones AllocatorMode = "agones"
)

type AllocationConfig struct {
	Mode AllocatorMode `json:"mode"`
	// GameServer가 있는 네임스페이스.
	Namespace string `json:"namespace"`
	// GameServer 포트 중 클라이언트에 알려줄 포트 이름. 없으면 첫 번째 포트.
	PortName string     `json:"portName"`
	Fake     FakeConfig `json:"fake"`
}

type FakeConfig struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
	// 0이면 무제한.
	Capacity int `json:"capacity"`
}

type RoutingMode string

const (
	RoutingDirect  RoutingMode = "direct"
	RoutingQuilkin RoutingMode = "quilkin"
)

type RoutingConfig struct {
	Mode    RoutingMode   `json:"mode"`
	Direct  DirectConfig  `json:"direct"`
	Quilkin QuilkinConfig `json:"quilkin"`
}

// DirectConfig의 PublicHost가 비어 있으면 게임 서버의 노드 IP를 그대로 준다.
type DirectConfig struct {
	PublicHost string `json:"publicHost"`
}

type QuilkinConfig struct {
	PublicHost       string `json:"publicHost"`
	PublicPort       int    `json:"publicPort"`
	TokenLengthBytes int    `json:"tokenLengthBytes"`
	TokenAnnotation  string `json:"tokenAnnotation"`
}

// Default는 파일에 없는 항목에 쓰는 기본값이다. 게임 모드는 기본값이 없어서 파일에 꼭 적어야 한다.
func Default() Config {
	return Config{
		GRPCAddr: ":9090",
		HTTPAddr: ":8081",
		Matchmaking: MatchmakingConfig{
			TickInterval:      Duration(500 * time.Millisecond),
			QueueTimeout:      Duration(120 * time.Second),
			IdleTimeout:       Duration(30 * time.Second),
			TicketRetention:   Duration(300 * time.Second),
			AllocationTimeout: Duration(10 * time.Second),
			MatchTimeout:      Duration(5 * time.Second),
			NoCapacityBackoff: Duration(2 * time.Second),
		},
		Redis:     RedisConfig{Addr: "127.0.0.1:6379"},
		OpenMatch: OpenMatchConfig{Addr: "127.0.0.1:50581", MMFHost: "http://127.0.0.1", MMFPort: 50502},
		Allocation: AllocationConfig{
			Mode:      AllocatorFake,
			Namespace: "default",
			PortName:  "default",
			Fake:      FakeConfig{Address: "127.0.0.1", Port: 7777},
		},
		Routing: RoutingConfig{
			Mode: RoutingDirect,
			Quilkin: QuilkinConfig{
				PublicPort:       7777,
				TokenLengthBytes: 16,
				TokenAnnotation:  "quilkin.dev/tokens",
			},
		},
	}
}

// Load는 기본값 위에 YAML 파일을 덮어쓰고 검증한다.
func Load(path string) (Config, error) {
	cfg := Default()
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	if err := yaml.UnmarshalStrict(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config %s: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, fmt.Errorf("invalid config %s: %w", path, err)
	}
	return cfg, nil
}

func (c Config) Validate() error {
	var errs []error
	if err := c.MatchmakingOptions().Validate(); err != nil {
		errs = append(errs, fmt.Errorf("matchmaking: %w", err))
	}
	if time.Duration(c.Matchmaking.TicketRetention) < time.Second {
		errs = append(errs, errors.New("matchmaking.ticketRetention must be at least 1s"))
	}
	if strings.TrimSpace(c.Redis.Addr) == "" {
		errs = append(errs, errors.New("redis.addr is required"))
	}
	if strings.TrimSpace(c.OpenMatch.Addr) == "" {
		errs = append(errs, errors.New("openMatch.addr is required"))
	}
	// 스킴이 없으면 om-core가 "127.0.0.1:50502"의 127.0.0.1을 스킴으로 읽어 MMF에 접속하지 못한다.
	if u, err := url.Parse(c.OpenMatch.MMFHost); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		errs = append(errs, fmt.Errorf("openMatch.mmfHost must be a URL like http://127.0.0.1, got %q", c.OpenMatch.MMFHost))
	}
	if p := c.OpenMatch.MMFPort; p < 1 || p > 65535 {
		errs = append(errs, errors.New("openMatch.mmfPort must be between 1 and 65535"))
	}
	switch c.Allocation.Mode {
	case AllocatorFake, AllocatorAgones:
	default:
		errs = append(errs, fmt.Errorf("allocation.mode must be %q or %q", AllocatorFake, AllocatorAgones))
	}
	switch c.Routing.Mode {
	case RoutingDirect:
	case RoutingQuilkin:
		if strings.TrimSpace(c.Routing.Quilkin.PublicHost) == "" {
			errs = append(errs, errors.New("routing.quilkin.publicHost is required when routing.mode is quilkin"))
		}
	default:
		errs = append(errs, fmt.Errorf("routing.mode must be %q or %q", RoutingDirect, RoutingQuilkin))
	}
	if n := c.Routing.Quilkin.TokenLengthBytes; n < 8 || n > 64 {
		errs = append(errs, errors.New("routing.quilkin.tokenLengthBytes must be between 8 and 64"))
	}
	return errors.Join(errs...)
}

// MatchmakingOptions는 설정을 매칭 도메인의 옵션으로 바꾼다.
func (c Config) MatchmakingOptions() matchmaking.Options {
	m := c.Matchmaking
	modes := make(map[string]matchmaking.GameModeOptions, len(m.GameModes))
	for name, gm := range m.GameModes {
		modes[name] = matchmaking.GameModeOptions{
			MinPlayers:    gm.MinPlayers,
			MaxPlayers:    gm.MaxPlayers,
			MaxWait:       time.Duration(gm.MaxWait),
			FleetSelector: gm.FleetSelector,
		}
	}
	return matchmaking.Options{
		TickInterval:      time.Duration(m.TickInterval),
		QueueTimeout:      time.Duration(m.QueueTimeout),
		IdleTimeout:       time.Duration(m.IdleTimeout),
		AllocationTimeout: time.Duration(m.AllocationTimeout),
		MatchTimeout:      time.Duration(m.MatchTimeout),
		NoCapacityBackoff: time.Duration(m.NoCapacityBackoff),
		GameModes:         modes,
	}
}

// Duration은 YAML에서 "500ms", "20s" 같은 문자열로 적는 시간이다.
type Duration time.Duration

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("duration must be a string like \"500ms\" or \"20s\": %w", err)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(time.Duration(d).String()) }
