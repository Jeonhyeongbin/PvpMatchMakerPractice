using System.Text.Json;
using k8s;
using k8s.Autorest;
using Microsoft.Extensions.Options;

namespace Matchmaker.Api.Allocation;

/// <summary>
/// Kubernetes API에 GameServerAllocation 리소스를 생성해 Agones에 게임 서버를 요청한다.
/// 필요한 RBAC: allocation.agones.dev / gameserverallocations / create
/// </summary>
public sealed class AgonesGameServerAllocator(
    IKubernetes kubernetes,
    IOptions<AllocationOptions> options,
    ILogger<AgonesGameServerAllocator> logger) : IGameServerAllocator
{
    private const string Group = "allocation.agones.dev";
    private const string Version = "v1";
    private const string Plural = "gameserverallocations";

    private readonly AllocationOptions _options = options.Value;

    public async Task<AllocationResult> AllocateAsync(AllocationRequest request, CancellationToken cancellationToken)
    {
        var body = BuildRequestBody(request);
        try
        {
            var response = await kubernetes.CustomObjects.CreateNamespacedCustomObjectAsync(
                body, Group, Version, _options.Namespace, Plural, cancellationToken: cancellationToken);

            var json = response is JsonElement element ? element : JsonSerializer.SerializeToElement(response);
            var result = AgonesAllocationResponseParser.Parse(json, _options.PortName);
            if (result.Status == AllocationStatus.Allocated)
            {
                logger.LogInformation(
                    "Allocated {GameServer} ({Address}:{Port}) on {Node} for match {MatchId}",
                    result.GameServer!.Name, result.GameServer.Address, result.GameServer.Port, result.GameServer.NodeName, request.MatchId);
            }

            return result;
        }
        catch (HttpOperationException ex)
        {
            logger.LogWarning(ex, "GameServerAllocation API call failed: {Status} {Body}", ex.Response.StatusCode, ex.Response.Content);
            return AllocationResult.Failed($"Kubernetes API returned {(int)ex.Response.StatusCode}");
        }
        catch (HttpRequestException ex)
        {
            logger.LogWarning(ex, "Could not reach Kubernetes API");
            return AllocationResult.Failed("Kubernetes API unreachable");
        }
    }

    /// <summary>GameServerAllocation 리소스 본문. spec.metadata의 라벨·어노테이션은 할당된 GameServer에 그대로 적용된다.</summary>
    public static object BuildRequestBody(AllocationRequest request) => new
    {
        apiVersion = $"{Group}/{Version}",
        kind = "GameServerAllocation",
        spec = new
        {
            selectors = new[] { new { matchLabels = request.Selector } },
            metadata = new
            {
                labels = request.Labels,
                annotations = request.Annotations,
            },
        },
    };
}

public static class AgonesAllocationResponseParser
{
    /// <summary>GameServerAllocation 응답의 status를 해석한다.</summary>
    public static AllocationResult Parse(JsonElement response, string portName)
    {
        if (!response.TryGetProperty("status", out var status) || !status.TryGetProperty("state", out var stateElement))
        {
            return AllocationResult.Failed("Allocation response has no status.state");
        }

        var state = stateElement.GetString();
        switch (state)
        {
            case "Allocated":
                break;
            case "UnAllocated":
                return AllocationResult.NoCapacity();
            case "Contention":
                return AllocationResult.Failed("Allocation contention");
            default:
                return AllocationResult.Failed($"Unknown allocation state '{state}'");
        }

        var name = status.TryGetProperty("gameServerName", out var n) ? n.GetString() : null;
        var address = status.TryGetProperty("address", out var a) ? a.GetString() : null;
        var nodeName = status.TryGetProperty("nodeName", out var node) ? node.GetString() : null;
        var port = SelectPort(status, portName);

        if (string.IsNullOrEmpty(name) || string.IsNullOrEmpty(address) || port is null)
        {
            return AllocationResult.Failed("Allocated response is missing gameServerName, address or ports");
        }

        return AllocationResult.Allocated(new AllocatedGameServer(name, address, port.Value, nodeName));
    }

    private static int? SelectPort(JsonElement status, string portName)
    {
        if (!status.TryGetProperty("ports", out var ports) || ports.ValueKind != JsonValueKind.Array || ports.GetArrayLength() == 0)
        {
            return null;
        }

        foreach (var p in ports.EnumerateArray())
        {
            if (p.TryGetProperty("name", out var pn) && pn.GetString() == portName && p.TryGetProperty("port", out var pv))
            {
                return pv.GetInt32();
            }
        }

        return ports[0].TryGetProperty("port", out var first) ? first.GetInt32() : null;
    }
}
