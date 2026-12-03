using System.Collections.Concurrent;
using System.Diagnostics;
using Matchmaker.Api.Allocation;
using Matchmaker.Api.Observability;
using Matchmaker.Api.Routing;
using Microsoft.Extensions.Options;

namespace Matchmaker.Api.Matchmaking;

/// <summary>
/// 매칭 루프 한 번(RunOnceAsync)의 로직. 테스트에서 직접 호출할 수 있도록 BackgroundService와 분리했다.
/// 1. 오래된 티켓 만료, 보관 기간이 지난 티켓 정리
/// 2. 모드별로 매치를 만들 수 있으면 GameServer를 할당하고 결과를 티켓에 기록
/// </summary>
public sealed class MatchmakingEngine(
    MatchmakingQueues queues,
    TicketStore store,
    IGameServerAllocator allocator,
    IConnectionRouter router,
    IOptions<MatchmakingOptions> options,
    TimeProvider time,
    MatchmakingMetrics metrics,
    ILogger<MatchmakingEngine> logger)
{
    public const string MatchIdKey = "matchmaker/match-id";
    public const string GameModeKey = "matchmaker/game-mode";
    public const string PlayersAnnotation = "matchmaker/players";

    private readonly MatchmakingOptions _options = options.Value;
    private readonly ConcurrentDictionary<string, DateTimeOffset> _retryAfter = new(StringComparer.OrdinalIgnoreCase);

    public async Task RunOnceAsync(CancellationToken cancellationToken)
    {
        var now = time.GetUtcNow();
        ExpireQueuedTickets(now);
        store.PurgeCompletedBefore(now - TimeSpan.FromSeconds(_options.TicketRetentionSeconds));

        await Task.WhenAll(queues.All.Select(q => ProcessQueueAsync(q, cancellationToken)));

        foreach (var queue in queues.All)
        {
            metrics.SetQueueSize(queue.GameMode, queue.Count);
        }
    }

    private void ExpireQueuedTickets(DateTimeOffset now)
    {
        var cutoff = now - TimeSpan.FromSeconds(_options.QueueTimeoutSeconds);
        foreach (var queue in queues.All)
        {
            foreach (var ticket in queue.RemoveCreatedBefore(cutoff))
            {
                if (ticket.TryExpire(now))
                {
                    Complete(ticket, TicketStatus.Expired);
                }
            }
        }
    }

    private async Task ProcessQueueAsync(MatchmakingQueue queue, CancellationToken cancellationToken)
    {
        if (_retryAfter.TryGetValue(queue.GameMode, out var retryAfter) && time.GetUtcNow() < retryAfter)
        {
            return;
        }

        // 한 틱에 가능한 만큼 매치를 만든다. 할당이 실패하면 이 모드는 다음 틱으로 미룬다.
        while (!cancellationToken.IsCancellationRequested)
        {
            var candidates = queue.TryTakeMatch(time.GetUtcNow());
            if (candidates.Count == 0) return;

            // 큐에서 꺼내는 사이 취소된 티켓은 버린다.
            var players = candidates.Where(t => t.TryBeginAllocation()).ToList();
            if (players.Count < queue.Options.MinPlayers)
            {
                ReturnToQueue(queue, players);
                return;
            }

            if (!await TryAllocateMatchAsync(queue, players, cancellationToken))
            {
                return;
            }
        }
    }

    private async Task<bool> TryAllocateMatchAsync(MatchmakingQueue queue, List<Ticket> players, CancellationToken cancellationToken)
    {
        var matchId = Guid.NewGuid().ToString("N");
        var routing = router.Prepare(players);

        var annotations = new Dictionary<string, string>(routing.Annotations)
        {
            [MatchIdKey] = matchId,
            [PlayersAnnotation] = string.Join(',', players.Select(p => p.PlayerId)),
        };
        var labels = new Dictionary<string, string>
        {
            [MatchIdKey] = matchId,
            [GameModeKey] = queue.GameMode,
        };
        var request = new AllocationRequest(matchId, queue.GameMode, queue.Options.FleetSelector, labels, annotations);

        var stopwatch = Stopwatch.StartNew();
        AllocationResult result;
        try
        {
            result = await allocator.AllocateAsync(request, cancellationToken);
        }
        catch (OperationCanceledException)
        {
            ReturnToQueue(queue, players);
            throw;
        }
        catch (Exception ex)
        {
            logger.LogError(ex, "Allocator threw for match {MatchId}", matchId);
            result = AllocationResult.Failed(ex.Message);
        }

        metrics.AllocationFinished(queue.GameMode, result.Status, stopwatch.Elapsed);
        var now = time.GetUtcNow();

        switch (result.Status)
        {
            case AllocationStatus.Allocated:
                foreach (var player in players)
                {
                    var assignment = router.CreateAssignment(matchId, result.GameServer!, player, routing);
                    if (player.TryAssign(assignment, now))
                    {
                        metrics.Matched(queue.GameMode, now - player.CreatedAt);
                        Complete(player, TicketStatus.Matched);
                    }
                }

                _retryAfter.TryRemove(queue.GameMode, out _);
                logger.LogInformation(
                    "Match {MatchId} ({GameMode}, {PlayerCount} players) -> {GameServer}",
                    matchId, queue.GameMode, players.Count, result.GameServer!.Name);
                return true;

            case AllocationStatus.NoCapacity:
                logger.LogWarning("No Ready GameServer for {GameMode}; {PlayerCount} players returned to queue", queue.GameMode, players.Count);
                ReturnToQueue(queue, players);
                BackOff(queue.GameMode, now);
                return false;

            default:
                logger.LogWarning("Allocation failed for {GameMode}: {Error}", queue.GameMode, result.Error);
                var retry = new List<Ticket>(players.Count);
                foreach (var player in players)
                {
                    if (player.AllocationAttempts >= _options.MaxAllocationAttempts && player.TryFail(result.Error ?? "Allocation failed", now))
                    {
                        Complete(player, TicketStatus.Failed);
                    }
                    else
                    {
                        retry.Add(player);
                    }
                }

                ReturnToQueue(queue, retry);
                BackOff(queue.GameMode, now);
                return false;
        }
    }

    private static void ReturnToQueue(MatchmakingQueue queue, List<Ticket> players)
    {
        var returned = players.Where(p => p.TryReturnToQueue()).ToList();
        queue.ReturnToFront(returned);
    }

    private void BackOff(string gameMode, DateTimeOffset now) =>
        _retryAfter[gameMode] = now + TimeSpan.FromMilliseconds(_options.NoCapacityBackoffMs);

    private void Complete(Ticket ticket, TicketStatus status)
    {
        store.Release(ticket);
        metrics.TicketCompleted(ticket.GameMode, status);
    }
}
