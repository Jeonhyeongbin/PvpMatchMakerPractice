using Matchmaker.Api.Allocation;
using Matchmaker.Api.Matchmaking;
using Matchmaker.Api.Observability;
using Matchmaker.Api.Routing;
using Microsoft.Extensions.Logging.Abstractions;
using Microsoft.Extensions.Options;

namespace Matchmaker.Tests;

public sealed class ManualTimeProvider(DateTimeOffset start) : TimeProvider
{
    public DateTimeOffset Now { get; private set; } = start;

    public override DateTimeOffset GetUtcNow() => Now;

    public void Advance(TimeSpan by) => Now += by;
}

/// <summary>미리 정해 둔 결과를 순서대로 돌려주고, 받은 요청을 기록하는 할당기.</summary>
public sealed class ScriptedAllocator : IGameServerAllocator
{
    private readonly Queue<AllocationResult> _scripted = new();
    private int _count;

    public List<AllocationRequest> Requests { get; } = [];

    public ScriptedAllocator Then(AllocationResult result)
    {
        _scripted.Enqueue(result);
        return this;
    }

    public Task<AllocationResult> AllocateAsync(AllocationRequest request, CancellationToken cancellationToken)
    {
        Requests.Add(request);
        var result = _scripted.Count > 0
            ? _scripted.Dequeue()
            : AllocationResult.Allocated(new AllocatedGameServer($"gs-{++_count}", "10.0.0.1", 7000 + _count, "node-a"));
        return Task.FromResult(result);
    }
}

/// <summary>엔진과 그 의존성을 한 번에 구성하는 테스트 하네스.</summary>
public sealed class Harness
{
    public const string Mode = "elimination";

    public ManualTimeProvider Time { get; } = new(new DateTimeOffset(2026, 1, 1, 0, 0, 0, TimeSpan.Zero));
    public ScriptedAllocator Allocator { get; } = new();
    public MatchmakingOptions Options { get; }
    public TicketStore Store { get; } = new();
    public MatchmakingQueues Queues { get; }
    public TicketService Tickets { get; }
    public MatchmakingEngine Engine { get; }

    public Harness(int minPlayers = 2, int maxPlayers = 4, int maxWaitSeconds = 10, IConnectionRouter? router = null)
    {
        Options = new MatchmakingOptions
        {
            QueueTimeoutSeconds = 120,
            TicketRetentionSeconds = 300,
            MaxAllocationAttempts = 2,
            NoCapacityBackoffMs = 2000,
            GameModes =
            {
                [Mode] = new GameModeOptions
                {
                    MinPlayers = minPlayers,
                    MaxPlayers = maxPlayers,
                    MaxWaitSeconds = maxWaitSeconds,
                    FleetSelector = { ["agones.dev/fleet"] = "lyra" },
                },
            },
        };

        var options = Microsoft.Extensions.Options.Options.Create(Options);
        var metrics = new MatchmakingMetrics();
        Queues = new MatchmakingQueues(options);
        Tickets = new TicketService(Store, Queues, Time, metrics);
        Engine = new MatchmakingEngine(
            Queues, Store, Allocator, router ?? new DirectConnectionRouter(), options, Time, metrics,
            NullLogger<MatchmakingEngine>.Instance);
    }

    public Ticket Enqueue(string playerId)
    {
        var result = Tickets.Create(playerId, Mode);
        Assert.Equal(CreateTicketOutcome.Created, result.Outcome);
        return result.Ticket!;
    }

    public Task TickAsync() => Engine.RunOnceAsync(CancellationToken.None);

    public static QuilkinConnectionRouter QuilkinRouter(string host = "proxy.example.com", int port = 7777) =>
        new(Microsoft.Extensions.Options.Options.Create(new RoutingOptions
        {
            Mode = RoutingMode.Quilkin,
            Quilkin = { PublicHost = host, PublicPort = port, TokenLengthBytes = 16 },
        }));
}
