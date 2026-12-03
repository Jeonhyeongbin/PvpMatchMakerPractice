using System.Collections.Concurrent;

namespace Matchmaker.Api.Matchmaking;

/// <summary>
/// 인메모리 티켓 저장소. 플레이어당 활성 티켓은 하나만 허용한다.
/// 단일 인스턴스 전제이며, 수평 확장 시 Redis 같은 외부 저장소로 교체해야 한다.
/// </summary>
public sealed class TicketStore
{
    private readonly ConcurrentDictionary<string, Ticket> _tickets = new();
    private readonly Dictionary<string, Ticket> _activeByPlayer = new(StringComparer.Ordinal);
    private readonly Lock _playerGate = new();

    public int Count => _tickets.Count;

    public bool TryAdd(Ticket ticket, out Ticket? existingActive)
    {
        lock (_playerGate)
        {
            if (_activeByPlayer.TryGetValue(ticket.PlayerId, out var current) && current.IsActive)
            {
                existingActive = current;
                return false;
            }

            _activeByPlayer[ticket.PlayerId] = ticket;
            _tickets[ticket.Id] = ticket;
            existingActive = null;
            return true;
        }
    }

    public Ticket? Get(string ticketId) => _tickets.GetValueOrDefault(ticketId);

    /// <summary>티켓이 완료 상태가 되면 호출해 플레이어가 다시 큐에 들어올 수 있게 한다.</summary>
    public void Release(Ticket ticket)
    {
        lock (_playerGate)
        {
            if (_activeByPlayer.TryGetValue(ticket.PlayerId, out var current) && ReferenceEquals(current, ticket))
            {
                _activeByPlayer.Remove(ticket.PlayerId);
            }
        }
    }

    /// <summary>보관 기간이 지난 완료 티켓을 제거한다.</summary>
    public int PurgeCompletedBefore(DateTimeOffset cutoff)
    {
        var removed = 0;
        foreach (var (id, ticket) in _tickets)
        {
            if (ticket.CompletedAt is { } completedAt && completedAt < cutoff && _tickets.TryRemove(id, out _))
            {
                Release(ticket);
                removed++;
            }
        }

        return removed;
    }
}
