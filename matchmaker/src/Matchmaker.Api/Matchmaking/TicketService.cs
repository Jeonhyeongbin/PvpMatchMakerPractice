using Matchmaker.Api.Observability;

namespace Matchmaker.Api.Matchmaking;

public enum CreateTicketOutcome
{
    Created,
    UnknownGameMode,
    PlayerAlreadyQueued,
}

public sealed record CreateTicketResult(CreateTicketOutcome Outcome, Ticket? Ticket = null);

public enum CancelTicketOutcome
{
    Cancelled,
    NotFound,

    /// <summary>이미 할당 중이거나 완료된 티켓.</summary>
    NotCancellable,
}

public sealed class TicketService(TicketStore store, MatchmakingQueues queues, TimeProvider time, MatchmakingMetrics metrics)
{
    public CreateTicketResult Create(string playerId, string gameMode)
    {
        if (!queues.TryGet(gameMode, out var queue))
        {
            return new CreateTicketResult(CreateTicketOutcome.UnknownGameMode);
        }

        var ticket = new Ticket(Guid.NewGuid().ToString("N"), playerId, queue.GameMode, time.GetUtcNow());
        if (!store.TryAdd(ticket, out var existing))
        {
            return new CreateTicketResult(CreateTicketOutcome.PlayerAlreadyQueued, existing);
        }

        queue.Enqueue(ticket);
        metrics.TicketCreated(queue.GameMode);
        return new CreateTicketResult(CreateTicketOutcome.Created, ticket);
    }

    public Ticket? Get(string ticketId) => store.Get(ticketId);

    public CancelTicketOutcome Cancel(string ticketId)
    {
        var ticket = store.Get(ticketId);
        if (ticket is null) return CancelTicketOutcome.NotFound;

        if (!ticket.TryCancel(time.GetUtcNow()))
        {
            return CancelTicketOutcome.NotCancellable;
        }

        if (queues.TryGet(ticket.GameMode, out var queue))
        {
            queue.Remove(ticket.Id);
        }

        store.Release(ticket);
        metrics.TicketCompleted(ticket.GameMode, TicketStatus.Cancelled);
        return CancelTicketOutcome.Cancelled;
    }
}
