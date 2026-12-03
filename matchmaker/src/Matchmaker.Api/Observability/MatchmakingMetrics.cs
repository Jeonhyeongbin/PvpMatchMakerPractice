using Matchmaker.Api.Allocation;
using Matchmaker.Api.Matchmaking;
using Prometheus;

namespace Matchmaker.Api.Observability;

/// <summary>/metrics 로 노출되는 매치메이커 지표. Grafana 대시보드에서 사용한다.</summary>
public sealed class MatchmakingMetrics
{
    private static readonly Counter TicketsCreated = Metrics.CreateCounter(
        "matchmaker_tickets_created_total", "Tickets created.", "game_mode");

    private static readonly Counter TicketsCompleted = Metrics.CreateCounter(
        "matchmaker_tickets_completed_total", "Tickets that reached a final state.", "game_mode", "status");

    private static readonly Counter Allocations = Metrics.CreateCounter(
        "matchmaker_allocations_total", "GameServer allocation attempts by result.", "game_mode", "result");

    private static readonly Histogram AllocationDuration = Metrics.CreateHistogram(
        "matchmaker_allocation_duration_seconds", "Time taken by a GameServer allocation call.",
        new HistogramConfiguration
        {
            LabelNames = ["game_mode"],
            Buckets = Histogram.ExponentialBuckets(0.01, 2, 10),
        });

    private static readonly Histogram TimeToMatch = Metrics.CreateHistogram(
        "matchmaker_time_to_match_seconds", "Time from ticket creation to match assignment.",
        new HistogramConfiguration
        {
            LabelNames = ["game_mode"],
            Buckets = [0.5, 1, 2, 5, 10, 20, 30, 60, 120],
        });

    private static readonly Gauge QueueSize = Metrics.CreateGauge(
        "matchmaker_queue_size", "Tickets waiting in queue.", "game_mode");

    public void TicketCreated(string gameMode) => TicketsCreated.WithLabels(gameMode).Inc();

    public void TicketCompleted(string gameMode, TicketStatus status) =>
        TicketsCompleted.WithLabels(gameMode, status.ToString()).Inc();

    public void AllocationFinished(string gameMode, AllocationStatus result, TimeSpan duration)
    {
        Allocations.WithLabels(gameMode, result.ToString()).Inc();
        AllocationDuration.WithLabels(gameMode).Observe(duration.TotalSeconds);
    }

    public void Matched(string gameMode, TimeSpan waited) => TimeToMatch.WithLabels(gameMode).Observe(waited.TotalSeconds);

    public void SetQueueSize(string gameMode, int size) => QueueSize.WithLabels(gameMode).Set(size);
}
