using Matchmaker.Api.Matchmaking;

namespace Matchmaker.Tests;

public class TicketServiceTests
{
    [Fact]
    public void Unknown_game_mode_is_rejected()
    {
        var h = new Harness();
        Assert.Equal(CreateTicketOutcome.UnknownGameMode, h.Tickets.Create("a", "battle-royale").Outcome);
    }

    [Fact]
    public void Game_mode_lookup_is_case_insensitive()
    {
        var h = new Harness();
        var result = h.Tickets.Create("a", "ELIMINATION");
        Assert.Equal(CreateTicketOutcome.Created, result.Outcome);
        Assert.Equal(Harness.Mode, result.Ticket!.GameMode);
    }

    [Fact]
    public void Player_cannot_hold_two_active_tickets()
    {
        var h = new Harness();
        var first = h.Enqueue("a");

        var second = h.Tickets.Create("a", Harness.Mode);

        Assert.Equal(CreateTicketOutcome.PlayerAlreadyQueued, second.Outcome);
        Assert.Same(first, second.Ticket);
    }

    [Fact]
    public void Cancel_removes_ticket_from_queue_and_frees_player()
    {
        var h = new Harness();
        var ticket = h.Enqueue("a");

        Assert.Equal(CancelTicketOutcome.Cancelled, h.Tickets.Cancel(ticket.Id));
        Assert.Equal(TicketStatus.Cancelled, ticket.Status);
        Assert.Equal(0, h.Queues.All.Single().Count);
        Assert.Equal(CreateTicketOutcome.Created, h.Tickets.Create("a", Harness.Mode).Outcome);
    }

    [Fact]
    public async Task Matched_ticket_cannot_be_cancelled()
    {
        var h = new Harness(minPlayers: 2, maxPlayers: 2);
        var a = h.Enqueue("a");
        h.Enqueue("b");
        await h.TickAsync();

        Assert.Equal(CancelTicketOutcome.NotCancellable, h.Tickets.Cancel(a.Id));
    }

    [Fact]
    public void Cancel_unknown_ticket_returns_not_found()
    {
        var h = new Harness();
        Assert.Equal(CancelTicketOutcome.NotFound, h.Tickets.Cancel("nope"));
    }

    [Fact]
    public async Task Ticket_cancelled_while_taken_from_queue_is_dropped_from_match()
    {
        var h = new Harness(minPlayers: 2, maxPlayers: 3);
        var a = h.Enqueue("a");
        var b = h.Enqueue("b");
        var c = h.Enqueue("c");

        // 큐에서 빠진 뒤 할당 직전에 취소되는 경합을 흉내낸다.
        Assert.True(c.TryCancel(h.Time.GetUtcNow()));

        await h.TickAsync();

        Assert.Equal(TicketStatus.Matched, a.Status);
        Assert.Equal(TicketStatus.Matched, b.Status);
        Assert.Equal(TicketStatus.Cancelled, c.Status);
        Assert.Equal("a,b", h.Allocator.Requests.Single().Annotations[MatchmakingEngine.PlayersAnnotation]);
    }
}
