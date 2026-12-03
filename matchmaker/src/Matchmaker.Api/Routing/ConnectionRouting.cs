using System.Security.Cryptography;
using Matchmaker.Api.Allocation;
using Matchmaker.Api.Matchmaking;
using Microsoft.Extensions.Options;

namespace Matchmaker.Api.Routing;

public enum RoutingMode
{
    /// <summary>클라이언트가 GameServer의 노드 IP:포트로 직접 접속한다.</summary>
    Direct,

    /// <summary>클라이언트는 Quilkin 프록시로 접속하고, 패킷 끝의 토큰으로 GameServer가 결정된다.</summary>
    Quilkin,
}

public sealed class RoutingOptions
{
    public const string SectionName = "Routing";

    public RoutingMode Mode { get; set; } = RoutingMode.Direct;

    public QuilkinRoutingOptions Quilkin { get; set; } = new();
}

public sealed class QuilkinRoutingOptions
{
    /// <summary>클라이언트가 접속할 Quilkin 프록시의 외부 주소 (LoadBalancer IP 또는 도메인).</summary>
    public string PublicHost { get; set; } = "";

    public int PublicPort { get; set; } = 7777;

    /// <summary>토큰 길이(바이트). Quilkin Capture 필터의 suffix 크기와 같아야 한다.</summary>
    public int TokenLengthBytes { get; set; } = 16;

    /// <summary>Quilkin의 Agones 프로바이더가 읽는 GameServer 어노테이션 키.</summary>
    public string TokenAnnotation { get; set; } = "quilkin.dev/tokens";
}

/// <summary>할당 전에 준비하는 매치 단위 라우팅 정보.</summary>
/// <param name="Annotations">GameServerAllocation에 실어 GameServer에 붙일 어노테이션.</param>
/// <param name="TokensByTicketId">티켓별 라우팅 토큰. Direct 모드에서는 비어 있다.</param>
public sealed record MatchRouting(
    IReadOnlyDictionary<string, string> Annotations,
    IReadOnlyDictionary<string, string> TokensByTicketId);

public interface IConnectionRouter
{
    MatchRouting Prepare(IReadOnlyList<Ticket> players);

    Assignment CreateAssignment(string matchId, AllocatedGameServer gameServer, Ticket ticket, MatchRouting routing);
}

public sealed class DirectConnectionRouter : IConnectionRouter
{
    private static readonly MatchRouting Empty = new(new Dictionary<string, string>(), new Dictionary<string, string>());

    public MatchRouting Prepare(IReadOnlyList<Ticket> players) => Empty;

    public Assignment CreateAssignment(string matchId, AllocatedGameServer gameServer, Ticket ticket, MatchRouting routing) =>
        new(matchId, gameServer.Address, gameServer.Port, RoutingToken: null, gameServer.Name);
}

/// <summary>
/// 플레이어마다 고유 토큰을 만들어 GameServer 어노테이션(quilkin.dev/tokens)에 등록한다.
/// Quilkin 관리 서버는 이 어노테이션을 보고 "토큰 → GameServer 엔드포인트" 표를 프록시에 배포하고,
/// 프록시는 패킷 끝 토큰을 떼어낸 뒤(Capture) 해당 GameServer로 전달한다(TokenRouter).
/// 클라이언트는 GameServer의 실제 IP를 알 수 없다.
/// </summary>
public sealed class QuilkinConnectionRouter(IOptions<RoutingOptions> options) : IConnectionRouter
{
    private readonly QuilkinRoutingOptions _options = options.Value.Quilkin;

    public MatchRouting Prepare(IReadOnlyList<Ticket> players)
    {
        var tokens = new Dictionary<string, string>(players.Count);
        foreach (var player in players)
        {
            tokens[player.Id] = Convert.ToBase64String(RandomNumberGenerator.GetBytes(_options.TokenLengthBytes));
        }

        var annotations = new Dictionary<string, string>
        {
            [_options.TokenAnnotation] = string.Join(',', tokens.Values),
        };

        return new MatchRouting(annotations, tokens);
    }

    public Assignment CreateAssignment(string matchId, AllocatedGameServer gameServer, Ticket ticket, MatchRouting routing) =>
        new(matchId, _options.PublicHost, _options.PublicPort, routing.TokensByTicketId[ticket.Id], gameServer.Name);
}

public static class RoutingServiceCollectionExtensions
{
    public static IServiceCollection AddConnectionRouting(this IServiceCollection services, IConfiguration configuration)
    {
        var section = configuration.GetSection(RoutingOptions.SectionName);
        services.AddOptions<RoutingOptions>()
            .Bind(section)
            .Validate(
                o => o.Mode != RoutingMode.Quilkin || !string.IsNullOrWhiteSpace(o.Quilkin.PublicHost),
                "Routing:Quilkin:PublicHost is required when Routing:Mode is Quilkin.")
            .Validate(
                o => o.Quilkin.TokenLengthBytes is >= 8 and <= 64,
                "Routing:Quilkin:TokenLengthBytes must be between 8 and 64.")
            .ValidateOnStart();

        var mode = section.GetValue(nameof(RoutingOptions.Mode), RoutingMode.Direct);
        if (mode == RoutingMode.Quilkin)
        {
            services.AddSingleton<IConnectionRouter, QuilkinConnectionRouter>();
        }
        else
        {
            services.AddSingleton<IConnectionRouter, DirectConnectionRouter>();
        }

        return services;
    }
}
