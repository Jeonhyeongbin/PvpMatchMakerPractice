using System.Net;
using System.Net.Http.Json;
using System.Text.Json;
using System.Text.Json.Serialization;
using Matchmaker.Api.Endpoints;
using Matchmaker.Api.Matchmaking;
using Microsoft.AspNetCore.Mvc.Testing;
using Microsoft.Extensions.DependencyInjection;
using Microsoft.Extensions.DependencyInjection.Extensions;
using Microsoft.Extensions.Hosting;

namespace Matchmaker.Tests;

/// <summary>실제 HTTP 파이프라인 + Fake 할당기로 티켓 생성부터 매칭까지 확인한다.</summary>
public class ApiTests : IClassFixture<ApiTests.Factory>
{
    private static readonly JsonSerializerOptions Json = new(JsonSerializerDefaults.Web) { Converters = { new JsonStringEnumConverter() } };

    private readonly Factory _factory;

    public ApiTests(Factory factory) => _factory = factory;

    public sealed class Factory : WebApplicationFactory<Program>
    {
        protected override void ConfigureWebHost(Microsoft.AspNetCore.Hosting.IWebHostBuilder builder)
        {
            builder.UseSetting("Matchmaking:GameModes:duel:MinPlayers", "2");
            builder.UseSetting("Matchmaking:GameModes:duel:MaxPlayers", "2");
            builder.UseSetting("Allocation:Mode", "Fake");
            builder.UseSetting("Allocation:Fake:Address", "192.168.0.10");
            builder.UseSetting("Allocation:Fake:Port", "7777");
            builder.ConfigureServices(services =>
            {
                // 매칭 루프는 테스트에서 직접 돌린다.
                services.RemoveAll<IHostedService>();
            });
        }
    }

    [Fact]
    public async Task Two_players_get_the_same_game_server()
    {
        var client = _factory.CreateClient();

        var t1 = await CreateTicket(client, "api-p1", "duel");
        var t2 = await CreateTicket(client, "api-p2", "duel");
        Assert.Equal(TicketStatus.Queued, t1.Status);

        await _factory.Services.GetRequiredService<MatchmakingEngine>().RunOnceAsync(CancellationToken.None);

        var r1 = await client.GetFromJsonAsync<TicketResponse>($"/v1/tickets/{t1.TicketId}", Json);
        var r2 = await client.GetFromJsonAsync<TicketResponse>($"/v1/tickets/{t2.TicketId}", Json);
        Assert.Equal(TicketStatus.Matched, r1!.Status);
        Assert.Equal("192.168.0.10", r1.Assignment!.Host);
        Assert.Equal(7777, r1.Assignment.Port);
        Assert.Equal(r1.Assignment.MatchId, r2!.Assignment!.MatchId);
    }

    [Fact]
    public async Task Duplicate_ticket_returns_conflict_with_existing_id()
    {
        var client = _factory.CreateClient();
        var first = await CreateTicket(client, "api-dup", "elimination");

        var response = await client.PostAsJsonAsync("/v1/tickets", new CreateTicketRequest("api-dup", "elimination"));

        Assert.Equal(HttpStatusCode.Conflict, response.StatusCode);
        var body = await response.Content.ReadFromJsonAsync<AlreadyQueuedResponse>(Json);
        Assert.Equal(first.TicketId, body!.ExistingTicketId);
    }

    [Theory]
    [InlineData(null, "elimination")]
    [InlineData("has,comma", "elimination")]
    [InlineData("ok-player", "unknown-mode")]
    public async Task Invalid_requests_return_400(string? playerId, string gameMode)
    {
        var client = _factory.CreateClient();
        var response = await client.PostAsJsonAsync("/v1/tickets", new CreateTicketRequest(playerId, gameMode));
        Assert.Equal(HttpStatusCode.BadRequest, response.StatusCode);
    }

    [Fact]
    public async Task Cancel_then_get_shows_cancelled()
    {
        var client = _factory.CreateClient();
        var ticket = await CreateTicket(client, "api-cancel", "elimination");

        var delete = await client.DeleteAsync($"/v1/tickets/{ticket.TicketId}");
        Assert.Equal(HttpStatusCode.NoContent, delete.StatusCode);

        var after = await client.GetFromJsonAsync<TicketResponse>($"/v1/tickets/{ticket.TicketId}", Json);
        Assert.Equal(TicketStatus.Cancelled, after!.Status);
    }

    [Fact]
    public async Task Health_and_metrics_endpoints_respond()
    {
        var client = _factory.CreateClient();
        Assert.Equal(HttpStatusCode.OK, (await client.GetAsync("/healthz")).StatusCode);
        var metrics = await client.GetStringAsync("/metrics");
        Assert.Contains("matchmaker_tickets_created_total", metrics);
    }

    private static async Task<TicketResponse> CreateTicket(HttpClient client, string playerId, string gameMode)
    {
        var response = await client.PostAsJsonAsync("/v1/tickets", new CreateTicketRequest(playerId, gameMode));
        Assert.Equal(HttpStatusCode.Created, response.StatusCode);
        return (await response.Content.ReadFromJsonAsync<TicketResponse>(Json))!;
    }
}
