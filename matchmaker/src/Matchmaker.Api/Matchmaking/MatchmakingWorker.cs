using Microsoft.Extensions.Options;

namespace Matchmaker.Api.Matchmaking;

/// <summary>설정된 주기마다 MatchmakingEngine을 돌리는 백그라운드 서비스.</summary>
public sealed class MatchmakingWorker(
    MatchmakingEngine engine,
    IOptions<MatchmakingOptions> options,
    ILogger<MatchmakingWorker> logger) : BackgroundService
{
    protected override async Task ExecuteAsync(CancellationToken stoppingToken)
    {
        using var timer = new PeriodicTimer(TimeSpan.FromMilliseconds(options.Value.TickIntervalMs));
        try
        {
            while (await timer.WaitForNextTickAsync(stoppingToken))
            {
                try
                {
                    await engine.RunOnceAsync(stoppingToken);
                }
                catch (Exception ex) when (ex is not OperationCanceledException)
                {
                    // 한 틱의 실패로 매칭 루프 전체가 멈추지 않게 한다.
                    logger.LogError(ex, "Matchmaking tick failed");
                }
            }
        }
        catch (OperationCanceledException) when (stoppingToken.IsCancellationRequested)
        {
        }
    }
}
