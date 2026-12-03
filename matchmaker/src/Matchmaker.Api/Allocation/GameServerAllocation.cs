namespace Matchmaker.Api.Allocation;

public enum AllocatorMode
{
    /// <summary>Kubernetes 없이 고정 주소를 돌려준다. 로컬 개발·테스트용.</summary>
    Fake,

    /// <summary>Kubernetes API로 Agones GameServerAllocation을 생성한다.</summary>
    Agones,
}

public sealed class AllocationOptions
{
    public const string SectionName = "Allocation";

    public AllocatorMode Mode { get; set; } = AllocatorMode.Fake;

    /// <summary>GameServer가 있는 네임스페이스.</summary>
    public string Namespace { get; set; } = "default";

    /// <summary>GameServer 포트 중 클라이언트에 알려줄 포트 이름. 없으면 첫 번째 포트를 쓴다.</summary>
    public string PortName { get; set; } = "default";

    public FakeAllocatorOptions Fake { get; set; } = new();
}

public sealed class FakeAllocatorOptions
{
    public string Address { get; set; } = "127.0.0.1";

    public int Port { get; set; } = 7777;

    /// <summary>할당 가능한 서버 수. null이면 무제한. NoCapacity 흐름을 로컬에서 시험할 때 사용.</summary>
    public int? Capacity { get; set; }
}

/// <param name="Selector">GameServer를 고를 matchLabels.</param>
/// <param name="Labels">할당된 GameServer에 붙일 라벨.</param>
/// <param name="Annotations">할당된 GameServer에 붙일 어노테이션 (Quilkin 토큰, 플레이어 목록 등).</param>
public sealed record AllocationRequest(
    string MatchId,
    string GameMode,
    IReadOnlyDictionary<string, string> Selector,
    IReadOnlyDictionary<string, string> Labels,
    IReadOnlyDictionary<string, string> Annotations);

public sealed record AllocatedGameServer(string Name, string Address, int Port, string? NodeName);

public enum AllocationStatus
{
    Allocated,

    /// <summary>조건에 맞는 Ready 상태 GameServer가 없음. Fleet 확장을 기다려야 한다.</summary>
    NoCapacity,

    /// <summary>API 오류, 경합(Contention) 등 재시도할 수 있는 실패.</summary>
    Error,
}

public sealed record AllocationResult(AllocationStatus Status, AllocatedGameServer? GameServer = null, string? Error = null)
{
    public static AllocationResult Allocated(AllocatedGameServer gameServer) => new(AllocationStatus.Allocated, gameServer);

    public static AllocationResult NoCapacity() => new(AllocationStatus.NoCapacity);

    public static AllocationResult Failed(string error) => new(AllocationStatus.Error, Error: error);
}

public interface IGameServerAllocator
{
    Task<AllocationResult> AllocateAsync(AllocationRequest request, CancellationToken cancellationToken);
}
