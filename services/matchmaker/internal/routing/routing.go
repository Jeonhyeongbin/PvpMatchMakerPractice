// Package routing은 클라이언트가 게임 서버에 어떻게 접속할지(직접 또는 Quilkin 프록시 경유)를 정한다.
package routing

import (
	"crypto/rand"
	"encoding/base64"
	"strings"

	"github.com/Jeonhyeongbin/PvpMatchMakerPractice/services/matchmaker/internal/allocation"
)

// Match는 할당 전에 준비하는 매치 단위 라우팅 정보다.
type Match struct {
	// GameServerAllocation에 실어 GameServer에 붙일 어노테이션.
	Annotations map[string]string
	// 티켓별 라우팅 토큰. Direct 모드에서는 비어 있다.
	TokensByTicket map[string]string
}

// Endpoint는 플레이어 한 명이 접속할 주소다.
type Endpoint struct {
	Host  string
	Port  int
	Token string
}

type Router interface {
	Prepare(ticketIDs []string) Match
	Endpoint(gs allocation.GameServer, ticketID string, m Match) Endpoint
}

// Direct는 클라이언트가 GameServer의 노드 IP:포트로 바로 접속하게 한다.
type Direct struct {
	// 비어 있지 않으면 노드 IP 대신 이 주소를 준다. 포트는 GameServer의 것을 그대로 쓴다.
	// 노드 IP가 클라이언트에서 닿지 않는 로컬 minikube에서, PC에 열어 둔 주소(127.0.0.1)를 줄 때 쓴다.
	PublicHost string
}

func (Direct) Prepare([]string) Match { return Match{} }

func (d Direct) Endpoint(gs allocation.GameServer, _ string, _ Match) Endpoint {
	host := gs.Address
	if d.PublicHost != "" {
		host = d.PublicHost
	}
	return Endpoint{Host: host, Port: gs.Port}
}

// Quilkin은 플레이어마다 고유 토큰을 만들어 GameServer 어노테이션(quilkin.dev/tokens)에 등록한다.
// Quilkin 관리 서버는 이 어노테이션을 보고 "토큰 → GameServer 엔드포인트" 표를 프록시에 배포하고,
// 프록시는 패킷 끝 토큰을 떼어낸 뒤(Capture) 해당 GameServer로 전달한다(TokenRouter).
// 클라이언트는 GameServer의 실제 IP를 알 수 없다.
type Quilkin struct {
	// 클라이언트가 접속할 Quilkin 프록시의 외부 주소 (LoadBalancer IP 또는 도메인).
	PublicHost string
	PublicPort int
	// 토큰 길이(바이트). Quilkin Capture 필터의 suffix 크기와 같아야 한다.
	TokenLength int
	// Quilkin의 Agones 프로바이더가 읽는 GameServer 어노테이션 키.
	TokenAnnotation string
}

func (q Quilkin) Prepare(ticketIDs []string) Match {
	tokens := make(map[string]string, len(ticketIDs))
	ordered := make([]string, 0, len(ticketIDs))
	for _, id := range ticketIDs {
		b := make([]byte, q.TokenLength)
		rand.Read(b) // Go 1.24부터 실패하지 않는다.
		token := base64.StdEncoding.EncodeToString(b)
		tokens[id] = token
		ordered = append(ordered, token)
	}
	return Match{
		Annotations:    map[string]string{q.TokenAnnotation: strings.Join(ordered, ",")},
		TokensByTicket: tokens,
	}
}

func (q Quilkin) Endpoint(_ allocation.GameServer, ticketID string, m Match) Endpoint {
	return Endpoint{Host: q.PublicHost, Port: q.PublicPort, Token: m.TokensByTicket[ticketID]}
}
