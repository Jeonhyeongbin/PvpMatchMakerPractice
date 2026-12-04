// Package metrics는 /metrics로 내보내는 매치메이커 지표다. Grafana 대시보드(M7)가 이 이름을 쓴다.
package metrics

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

type Metrics struct {
	ticketsCreated     *prometheus.CounterVec
	ticketsCompleted   *prometheus.CounterVec
	allocations        *prometheus.CounterVec
	allocationDuration *prometheus.HistogramVec
	timeToMatch        *prometheus.HistogramVec
	queueSize          *prometheus.GaugeVec
}

// New는 지표를 만들어 reg에 등록한다. 테스트마다 새 레지스트리를 넘기면 서로 섞이지 않는다.
func New(reg prometheus.Registerer) *Metrics {
	m := &Metrics{
		ticketsCreated: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "matchmaker_tickets_created_total", Help: "Tickets created.",
		}, []string{"game_mode"}),
		ticketsCompleted: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "matchmaker_tickets_completed_total", Help: "Tickets that reached a final state.",
		}, []string{"game_mode", "status"}),
		allocations: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "matchmaker_allocations_total", Help: "GameServer allocation attempts by result.",
		}, []string{"game_mode", "result"}),
		allocationDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "matchmaker_allocation_duration_seconds",
			Help:    "Time taken by a GameServer allocation call.",
			Buckets: prometheus.ExponentialBuckets(0.01, 2, 10),
		}, []string{"game_mode"}),
		timeToMatch: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "matchmaker_time_to_match_seconds",
			Help:    "Time from ticket creation to match assignment.",
			Buckets: []float64{0.5, 1, 2, 5, 10, 20, 30, 60, 120},
		}, []string{"game_mode"}),
		queueSize: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "matchmaker_queue_size", Help: "Tickets waiting in queue.",
		}, []string{"game_mode"}),
	}
	reg.MustRegister(m.ticketsCreated, m.ticketsCompleted, m.allocations, m.allocationDuration, m.timeToMatch, m.queueSize)
	return m
}

func (m *Metrics) TicketCreated(gameMode string) { m.ticketsCreated.WithLabelValues(gameMode).Inc() }

func (m *Metrics) TicketCompleted(gameMode, status string) {
	m.ticketsCompleted.WithLabelValues(gameMode, status).Inc()
}

func (m *Metrics) AllocationFinished(gameMode, result string, d time.Duration) {
	m.allocations.WithLabelValues(gameMode, result).Inc()
	m.allocationDuration.WithLabelValues(gameMode).Observe(d.Seconds())
}

func (m *Metrics) Matched(gameMode string, waited time.Duration) {
	m.timeToMatch.WithLabelValues(gameMode).Observe(waited.Seconds())
}

func (m *Metrics) SetQueueSize(gameMode string, size int) {
	m.queueSize.WithLabelValues(gameMode).Set(float64(size))
}
