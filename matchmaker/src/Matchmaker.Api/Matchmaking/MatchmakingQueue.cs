using Microsoft.Extensions.Options;

namespace Matchmaker.Api.Matchmaking;

/// <summary>게임 모드 하나의 대기열. 먼저 들어온 티켓이 먼저 매칭된다(FIFO).</summary>
public sealed class MatchmakingQueue(string gameMode, GameModeOptions options)
{
    private readonly LinkedList<Ticket> _tickets = new();
    private readonly Lock _gate = new();

    public string GameMode { get; } = gameMode;
    public GameModeOptions Options { get; } = options;

    public int Count { get { lock (_gate) return _tickets.Count; } }

    public void Enqueue(Ticket ticket)
    {
        lock (_gate) _tickets.AddLast(ticket);
    }

    public bool Remove(string ticketId)
    {
        lock (_gate)
        {
            for (var node = _tickets.First; node is not null; node = node.Next)
            {
                if (node.Value.Id == ticketId)
                {
                    _tickets.Remove(node);
                    return true;
                }
            }

            return false;
        }
    }

    /// <summary>
    /// 매치를 만들 수 있으면 해당 티켓들을 큐에서 꺼내 반환한다.
    /// - 대기 인원이 MaxPlayers 이상이면 즉시 MaxPlayers명으로 매치
    /// - MinPlayers 이상이고 가장 오래 기다린 티켓이 MaxWait을 넘겼으면 현재 인원으로 매치
    /// </summary>
    public IReadOnlyList<Ticket> TryTakeMatch(DateTimeOffset now)
    {
        lock (_gate)
        {
            var count = _tickets.Count;
            if (count == 0) return [];

            int take;
            if (count >= Options.MaxPlayers)
            {
                take = Options.MaxPlayers;
            }
            else if (count >= Options.MinPlayers && now - _tickets.First!.Value.CreatedAt >= TimeSpan.FromSeconds(Options.MaxWaitSeconds))
            {
                take = count;
            }
            else
            {
                return [];
            }

            var match = new List<Ticket>(take);
            for (var i = 0; i < take; i++)
            {
                match.Add(_tickets.First!.Value);
                _tickets.RemoveFirst();
            }

            return match;
        }
    }

    /// <summary>할당에 실패한 티켓들을 원래 순서 그대로 큐 맨 앞에 되돌린다.</summary>
    public void ReturnToFront(IReadOnlyList<Ticket> tickets)
    {
        lock (_gate)
        {
            for (var i = tickets.Count - 1; i >= 0; i--)
            {
                _tickets.AddFirst(tickets[i]);
            }
        }
    }

    /// <summary>cutoff 이전에 생성된 티켓을 큐에서 제거해 반환한다.</summary>
    public IReadOnlyList<Ticket> RemoveCreatedBefore(DateTimeOffset cutoff)
    {
        lock (_gate)
        {
            List<Ticket>? removed = null;
            var node = _tickets.First;
            while (node is not null)
            {
                var next = node.Next;
                if (node.Value.CreatedAt < cutoff)
                {
                    (removed ??= []).Add(node.Value);
                    _tickets.Remove(node);
                }

                node = next;
            }

            return removed ?? (IReadOnlyList<Ticket>)[];
        }
    }
}

/// <summary>설정된 모든 게임 모드의 큐 목록. 모드 이름은 대소문자를 구분하지 않는다.</summary>
public sealed class MatchmakingQueues
{
    private readonly Dictionary<string, MatchmakingQueue> _queues;

    public MatchmakingQueues(IOptions<MatchmakingOptions> options)
    {
        _queues = options.Value.GameModes.ToDictionary(
            kv => kv.Key,
            kv => new MatchmakingQueue(kv.Key, kv.Value),
            StringComparer.OrdinalIgnoreCase);
    }

    public IEnumerable<MatchmakingQueue> All => _queues.Values;

    public bool TryGet(string gameMode, out MatchmakingQueue queue) => _queues.TryGetValue(gameMode, out queue!);
}
