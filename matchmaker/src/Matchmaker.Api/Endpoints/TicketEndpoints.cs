using System.Text.RegularExpressions;
using Matchmaker.Api.Matchmaking;
using Microsoft.AspNetCore.Http.HttpResults;
using Microsoft.Extensions.Options;

namespace Matchmaker.Api.Endpoints;

public sealed record CreateTicketRequest(string? PlayerId, string? GameMode);

public sealed record AssignmentResponse(string MatchId, string Host, int Port, string? RoutingToken);

public sealed record TicketResponse(
    string TicketId,
    string PlayerId,
    string GameMode,
    TicketStatus Status,
    DateTimeOffset CreatedAt,
    AssignmentResponse? Assignment,
    string? FailureReason)
{
    public static TicketResponse From(Ticket ticket)
    {
        var s = ticket.Snapshot();
        var assignment = s.Assignment is { } a ? new AssignmentResponse(a.MatchId, a.Host, a.Port, a.RoutingToken) : null;
        return new TicketResponse(s.Id, s.PlayerId, s.GameMode, s.Status, s.CreatedAt, assignment, s.FailureReason);
    }
}

public sealed record AlreadyQueuedResponse(string Error, string ExistingTicketId);

public sealed record GameModeResponse(string Name, int MinPlayers, int MaxPlayers, int MaxWaitSeconds);

public static partial class TicketEndpoints
{
    // 쉼표는 GameServer 어노테이션(플레이어 목록)의 구분자이므로 허용하지 않는다.
    [GeneratedRegex("^[A-Za-z0-9_.-]{1,64}$")]
    private static partial Regex PlayerIdPattern();

    public static IEndpointRouteBuilder MapTicketEndpoints(this IEndpointRouteBuilder app)
    {
        var v1 = app.MapGroup("/v1");

        v1.MapGet("/gamemodes", (IOptions<MatchmakingOptions> options) =>
            options.Value.GameModes
                .Select(kv => new GameModeResponse(kv.Key, kv.Value.MinPlayers, kv.Value.MaxPlayers, kv.Value.MaxWaitSeconds))
                .ToList());

        v1.MapPost("/tickets", CreateTicket);
        v1.MapGet("/tickets/{ticketId}", GetTicket);
        v1.MapDelete("/tickets/{ticketId}", CancelTicket);

        return app;
    }

    private static Results<Created<TicketResponse>, ValidationProblem, Conflict<AlreadyQueuedResponse>> CreateTicket(
        CreateTicketRequest request, TicketService tickets)
    {
        var errors = new Dictionary<string, string[]>();
        if (string.IsNullOrEmpty(request.PlayerId) || !PlayerIdPattern().IsMatch(request.PlayerId))
        {
            errors["playerId"] = ["playerId is required and may contain only letters, digits, '_', '.', '-' (max 64)."];
        }

        if (string.IsNullOrWhiteSpace(request.GameMode))
        {
            errors["gameMode"] = ["gameMode is required."];
        }

        if (errors.Count > 0) return TypedResults.ValidationProblem(errors);

        var result = tickets.Create(request.PlayerId!, request.GameMode!);
        return result.Outcome switch
        {
            CreateTicketOutcome.Created =>
                TypedResults.Created($"/v1/tickets/{result.Ticket!.Id}", TicketResponse.From(result.Ticket)),
            CreateTicketOutcome.PlayerAlreadyQueued =>
                TypedResults.Conflict(new AlreadyQueuedResponse("Player already has an active ticket.", result.Ticket!.Id)),
            _ =>
                TypedResults.ValidationProblem(new Dictionary<string, string[]>
                {
                    ["gameMode"] = [$"Unknown game mode '{request.GameMode}'."],
                }),
        };
    }

    private static Results<Ok<TicketResponse>, NotFound> GetTicket(string ticketId, TicketService tickets) =>
        tickets.Get(ticketId) is { } ticket ? TypedResults.Ok(TicketResponse.From(ticket)) : TypedResults.NotFound();

    private static Results<NoContent, NotFound, Conflict<string>> CancelTicket(string ticketId, TicketService tickets) =>
        tickets.Cancel(ticketId) switch
        {
            CancelTicketOutcome.Cancelled => TypedResults.NoContent(),
            CancelTicketOutcome.NotFound => TypedResults.NotFound(),
            _ => TypedResults.Conflict("Ticket is already allocating or completed."),
        };
}
