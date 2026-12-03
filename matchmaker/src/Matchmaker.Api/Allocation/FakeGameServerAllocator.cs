using Microsoft.Extensions.Options;

namespace Matchmaker.Api.Allocation;

/// <summary>
/// Kubernetes 없이 매칭 흐름을 시험하기 위한 할당기.
/// 로컬에서 띄운 Lyra 데디서버(예: 127.0.0.1:7777)에 바로 붙이는 용도로도 쓸 수 있다.
/// </summary>
public sealed class FakeGameServerAllocator(IOptions<AllocationOptions> options, ILogger<FakeGameServerAllocator> logger) : IGameServerAllocator
{
    private readonly FakeAllocatorOptions _options = options.Value.Fake;
    private int _allocated;

    public Task<AllocationResult> AllocateAsync(AllocationRequest request, CancellationToken cancellationToken)
    {
        var index = Interlocked.Increment(ref _allocated);
        if (_options.Capacity is { } capacity && index > capacity)
        {
            Interlocked.Decrement(ref _allocated);
            return Task.FromResult(AllocationResult.NoCapacity());
        }

        var gameServer = new AllocatedGameServer($"fake-{request.GameMode}-{index}", _options.Address, _options.Port, NodeName: null);
        logger.LogInformation("Fake allocation {GameServer} for match {MatchId}", gameServer.Name, request.MatchId);
        return Task.FromResult(AllocationResult.Allocated(gameServer));
    }
}
