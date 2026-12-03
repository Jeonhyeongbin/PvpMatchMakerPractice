using Matchmaker.Api.Allocation;
using Matchmaker.Api.Matchmaking;

namespace Matchmaker.Tests;

public class MatchmakingEngineTests
{
    [Fact]
    public async Task Full_lobby_is_matched_immediately()
    {
        var h = new Harness(minPlayers: 2, maxPlayers: 4);
        var tickets = Enumerable.Range(1, 4).Select(i => h.Enqueue($"p{i}")).ToList();

        await h.TickAsync();

        Assert.All(tickets, t => Assert.Equal(TicketStatus.Matched, t.Status));
        var matchIds = tickets.Select(t => t.Snapshot().Assignment!.MatchId).Distinct();
        Assert.Single(matchIds);
        Assert.Single(h.Allocator.Requests);
    }

    [Fact]
    public async Task Extra_players_stay_queued_for_the_next_match()
    {
        var h = new Harness(minPlayers: 2, maxPlayers: 4);
        var tickets = Enumerable.Range(1, 5).Select(i => h.Enqueue($"p{i}")).ToList();

        await h.TickAsync();

        Assert.All(tickets.Take(4), t => Assert.Equal(TicketStatus.Matched, t.Status));
        Assert.Equal(TicketStatus.Queued, tickets[4].Status);
    }

    [Fact]
    public async Task Partial_lobby_waits_until_max_wait_then_matches()
    {
        var h = new Harness(minPlayers: 2, maxPlayers: 4, maxWaitSeconds: 10);
        var a = h.Enqueue("a");
        var b = h.Enqueue("b");

        await h.TickAsync();
        Assert.Equal(TicketStatus.Queued, a.Status);
        Assert.Empty(h.Allocator.Requests);

        h.Time.Advance(TimeSpan.FromSeconds(10));
        await h.TickAsync();

        Assert.Equal(TicketStatus.Matched, a.Status);
        Assert.Equal(TicketStatus.Matched, b.Status);
    }

    [Fact]
    public async Task Below_min_players_never_matches()
    {
        var h = new Harness(minPlayers: 2, maxPlayers: 4, maxWaitSeconds: 10);
        var a = h.Enqueue("a");

        h.Time.Advance(TimeSpan.FromSeconds(60));
        await h.TickAsync();

        Assert.Equal(TicketStatus.Queued, a.Status);
        Assert.Empty(h.Allocator.Requests);
    }

    [Fact]
    public async Task No_capacity_returns_players_to_front_in_order_and_backs_off()
    {
        var h = new Harness(minPlayers: 2, maxPlayers: 2);
        h.Allocator.Then(AllocationResult.NoCapacity());
        var a = h.Enqueue("a");
        var b = h.Enqueue("b");
        var c = h.Enqueue("c");

        await h.TickAsync();
        Assert.All([a, b, c], t => Assert.Equal(TicketStatus.Queued, t.Status));
        Assert.Single(h.Allocator.Requests);

        // 백오프 중에는 할당을 다시 시도하지 않는다.
        h.Time.Advance(TimeSpan.FromMilliseconds(500));
        await h.TickAsync();
        Assert.Single(h.Allocator.Requests);

        // 백오프가 끝나면 원래 순서(a, b)대로 먼저 매칭된다.
        h.Time.Advance(TimeSpan.FromSeconds(2));
        await h.TickAsync();
        Assert.Equal(TicketStatus.Matched, a.Status);
        Assert.Equal(TicketStatus.Matched, b.Status);
        Assert.Equal(TicketStatus.Queued, c.Status);
    }

    [Fact]
    public async Task Repeated_allocation_errors_fail_the_ticket()
    {
        var h = new Harness(minPlayers: 2, maxPlayers: 2); // MaxAllocationAttempts = 2
        h.Allocator.Then(AllocationResult.Failed("boom")).Then(AllocationResult.Failed("boom"));
        var a = h.Enqueue("a");
        var b = h.Enqueue("b");

        await h.TickAsync();
        Assert.Equal(TicketStatus.Queued, a.Status);

        h.Time.Advance(TimeSpan.FromSeconds(3));
        await h.TickAsync();

        Assert.Equal(TicketStatus.Failed, a.Status);
        Assert.Equal(TicketStatus.Failed, b.Status);
        Assert.Equal("boom", a.Snapshot().FailureReason);

        // 실패한 플레이어는 다시 큐에 들어올 수 있다.
        Assert.Equal(CreateTicketOutcome.Created, h.Tickets.Create("a", Harness.Mode).Outcome);
    }

    [Fact]
    public async Task Queued_ticket_expires_after_timeout()
    {
        var h = new Harness(minPlayers: 2, maxPlayers: 4);
        var a = h.Enqueue("a");

        h.Time.Advance(TimeSpan.FromSeconds(121));
        await h.TickAsync();

        Assert.Equal(TicketStatus.Expired, a.Status);
        Assert.Equal(0, h.Queues.All.Single().Count);
    }

    [Fact]
    public async Task Completed_tickets_are_purged_after_retention()
    {
        var h = new Harness(minPlayers: 2, maxPlayers: 2);
        var a = h.Enqueue("a");
        h.Enqueue("b");
        await h.TickAsync();
        Assert.NotNull(h.Store.Get(a.Id));

        h.Time.Advance(TimeSpan.FromSeconds(301));
        await h.TickAsync();

        Assert.Null(h.Store.Get(a.Id));
    }

    [Fact]
    public async Task Allocation_request_carries_selector_labels_and_player_list()
    {
        var h = new Harness(minPlayers: 2, maxPlayers: 2);
        h.Enqueue("alice");
        h.Enqueue("bob");

        await h.TickAsync();

        var request = Assert.Single(h.Allocator.Requests);
        Assert.Equal("lyra", request.Selector["agones.dev/fleet"]);
        Assert.Equal(Harness.Mode, request.Labels[MatchmakingEngine.GameModeKey]);
        Assert.Equal(request.MatchId, request.Labels[MatchmakingEngine.MatchIdKey]);
        Assert.Equal("alice,bob", request.Annotations[MatchmakingEngine.PlayersAnnotation]);
    }

    [Fact]
    public async Task Direct_routing_returns_game_server_address()
    {
        var h = new Harness(minPlayers: 2, maxPlayers: 2);
        var a = h.Enqueue("a");
        h.Enqueue("b");

        await h.TickAsync();

        var assignment = a.Snapshot().Assignment!;
        Assert.Equal("10.0.0.1", assignment.Host);
        Assert.Equal(7001, assignment.Port);
        Assert.Null(assignment.RoutingToken);
    }

    [Fact]
    public async Task Quilkin_routing_hides_game_server_and_registers_unique_tokens()
    {
        var h = new Harness(minPlayers: 2, maxPlayers: 2, router: Harness.QuilkinRouter("proxy.example.com", 7777));
        var a = h.Enqueue("a");
        var b = h.Enqueue("b");

        await h.TickAsync();

        var aa = a.Snapshot().Assignment!;
        var ba = b.Snapshot().Assignment!;
        Assert.Equal("proxy.example.com", aa.Host);
        Assert.Equal(7777, aa.Port);
        Assert.NotNull(aa.RoutingToken);
        Assert.NotEqual(aa.RoutingToken, ba.RoutingToken);
        Assert.Equal(16, Convert.FromBase64String(aa.RoutingToken!).Length);

        var registered = h.Allocator.Requests.Single().Annotations["quilkin.dev/tokens"].Split(',');
        Assert.Equal(new[] { aa.RoutingToken!, ba.RoutingToken! }, registered);
    }
}
