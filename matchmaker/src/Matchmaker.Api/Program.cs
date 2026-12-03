using System.Text.Json.Serialization;
using Matchmaker.Api.Allocation;
using Matchmaker.Api.Endpoints;
using Matchmaker.Api.Matchmaking;
using Matchmaker.Api.Observability;
using Matchmaker.Api.Routing;
using Prometheus;

var builder = WebApplication.CreateBuilder(args);

// Kubernetes에서는 ConfigMap을 /app/config 에 마운트해 설정을 덮어쓴다.
builder.Configuration.AddJsonFile("config/appsettings.json", optional: true, reloadOnChange: false);

builder.Services.AddOptions<MatchmakingOptions>()
    .Bind(builder.Configuration.GetSection(MatchmakingOptions.SectionName))
    .Validate(o => o.GameModes.Count > 0, "At least one Matchmaking:GameModes entry is required.")
    .Validate(
        o => o.GameModes.Values.All(m => m.MinPlayers >= 1 && m.MaxPlayers >= m.MinPlayers),
        "Each game mode needs MinPlayers >= 1 and MaxPlayers >= MinPlayers.")
    .ValidateOnStart();

builder.Services.AddSingleton(TimeProvider.System);
builder.Services.AddSingleton<MatchmakingMetrics>();
builder.Services.AddSingleton<TicketStore>();
builder.Services.AddSingleton<MatchmakingQueues>();
builder.Services.AddSingleton<TicketService>();
builder.Services.AddSingleton<MatchmakingEngine>();
builder.Services.AddHostedService<MatchmakingWorker>();

builder.Services.AddGameServerAllocation(builder.Configuration);
builder.Services.AddConnectionRouting(builder.Configuration);

builder.Services.AddHealthChecks();
builder.Services.ConfigureHttpJsonOptions(o => o.SerializerOptions.Converters.Add(new JsonStringEnumConverter()));

var app = builder.Build();

app.UseHttpMetrics();
app.MapTicketEndpoints();
app.MapHealthChecks("/healthz");
app.MapMetrics();

app.Run();

public partial class Program;
