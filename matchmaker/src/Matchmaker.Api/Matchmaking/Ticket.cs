namespace Matchmaker.Api.Matchmaking;

public enum TicketStatus
{
    Queued,
    Allocating,
    Matched,
    Failed,
    Cancelled,
    Expired,
}

/// <summary>클라이언트가 게임 서버에 접속하는 데 필요한 정보.</summary>
/// <param name="RoutingToken">Quilkin 모드에서 클라이언트가 모든 UDP 패킷 끝에 붙여야 하는 토큰(base64). Direct 모드에서는 null.</param>
public sealed record Assignment(string MatchId, string Host, int Port, string? RoutingToken, string GameServerName);

public sealed record TicketSnapshot(
    string Id,
    string PlayerId,
    string GameMode,
    TicketStatus Status,
    DateTimeOffset CreatedAt,
    Assignment? Assignment,
    string? FailureReason);

/// <summary>
/// 매칭 티켓. 상태 전이는 모두 Try* 메서드로만 일어나며 원자적이다.
/// (예: 플레이어 취소와 매칭 엔진의 할당 시작이 동시에 일어나도 하나만 성공한다)
/// </summary>
public sealed class Ticket(string id, string playerId, string gameMode, DateTimeOffset createdAt)
{
    private readonly Lock _gate = new();
    private TicketStatus _status = TicketStatus.Queued;
    private DateTimeOffset? _completedAt;
    private int _allocationAttempts;
    private Assignment? _assignment;
    private string? _failureReason;

    public string Id { get; } = id;
    public string PlayerId { get; } = playerId;
    public string GameMode { get; } = gameMode;
    public DateTimeOffset CreatedAt { get; } = createdAt;

    public TicketStatus Status { get { lock (_gate) return _status; } }
    public DateTimeOffset? CompletedAt { get { lock (_gate) return _completedAt; } }
    public int AllocationAttempts { get { lock (_gate) return _allocationAttempts; } }

    /// <summary>큐에 있거나 할당 중이면 활성. 활성 티켓이 있는 플레이어는 새 티켓을 만들 수 없다.</summary>
    public bool IsActive => Status is TicketStatus.Queued or TicketStatus.Allocating;

    public bool TryBeginAllocation()
    {
        lock (_gate)
        {
            if (_status != TicketStatus.Queued) return false;
            _status = TicketStatus.Allocating;
            _allocationAttempts++;
            return true;
        }
    }

    public bool TryReturnToQueue()
    {
        lock (_gate)
        {
            if (_status != TicketStatus.Allocating) return false;
            _status = TicketStatus.Queued;
            return true;
        }
    }

    public bool TryAssign(Assignment assignment, DateTimeOffset now)
    {
        lock (_gate)
        {
            if (_status != TicketStatus.Allocating) return false;
            _assignment = assignment;
            Complete(TicketStatus.Matched, now);
            return true;
        }
    }

    public bool TryFail(string reason, DateTimeOffset now)
    {
        lock (_gate)
        {
            if (_status != TicketStatus.Allocating) return false;
            _failureReason = reason;
            Complete(TicketStatus.Failed, now);
            return true;
        }
    }

    public bool TryCancel(DateTimeOffset now) => TryCompleteFromQueued(TicketStatus.Cancelled, now);

    public bool TryExpire(DateTimeOffset now) => TryCompleteFromQueued(TicketStatus.Expired, now);

    public TicketSnapshot Snapshot()
    {
        lock (_gate)
        {
            return new TicketSnapshot(Id, PlayerId, GameMode, _status, CreatedAt, _assignment, _failureReason);
        }
    }

    private bool TryCompleteFromQueued(TicketStatus to, DateTimeOffset now)
    {
        lock (_gate)
        {
            if (_status != TicketStatus.Queued) return false;
            Complete(to, now);
            return true;
        }
    }

    private void Complete(TicketStatus to, DateTimeOffset now)
    {
        _status = to;
        _completedAt = now;
    }
}
