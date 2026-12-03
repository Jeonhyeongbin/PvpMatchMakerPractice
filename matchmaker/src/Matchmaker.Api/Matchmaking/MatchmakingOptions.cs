namespace Matchmaker.Api.Matchmaking;

public sealed class MatchmakingOptions
{
    public const string SectionName = "Matchmaking";

    /// <summary>매칭 루프 주기.</summary>
    public int TickIntervalMs { get; set; } = 500;

    /// <summary>큐에서 이 시간 이상 매칭되지 않은 티켓은 Expired 처리.</summary>
    public int QueueTimeoutSeconds { get; set; } = 120;

    /// <summary>완료된 티켓(Matched/Failed/Cancelled/Expired)을 조회용으로 보관하는 시간.</summary>
    public int TicketRetentionSeconds { get; set; } = 300;

    /// <summary>할당 오류가 이 횟수만큼 반복되면 티켓을 Failed 처리.</summary>
    public int MaxAllocationAttempts { get; set; } = 3;

    /// <summary>Ready 상태 게임 서버가 없을 때 해당 모드의 할당 재시도를 미루는 시간.</summary>
    public int NoCapacityBackoffMs { get; set; } = 2000;

    public Dictionary<string, GameModeOptions> GameModes { get; set; } = new(StringComparer.OrdinalIgnoreCase);
}

public sealed class GameModeOptions
{
    public int MinPlayers { get; set; } = 2;

    public int MaxPlayers { get; set; } = 8;

    /// <summary>가장 오래 기다린 티켓이 이 시간을 넘기면 MinPlayers 이상일 때 바로 매치를 만든다.</summary>
    public int MaxWaitSeconds { get; set; } = 20;

    /// <summary>GameServerAllocation selector의 matchLabels. 모드별로 다른 Fleet을 고를 때 사용.</summary>
    public Dictionary<string, string> FleetSelector { get; set; } = new();
}
