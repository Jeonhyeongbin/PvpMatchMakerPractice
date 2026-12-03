using System.Text.Json;
using Matchmaker.Api.Allocation;

namespace Matchmaker.Tests;

public class AgonesAllocatorTests
{
    private static JsonElement Json(string json) => JsonDocument.Parse(json).RootElement;

    [Fact]
    public void Parses_allocated_response_and_picks_named_port()
    {
        var response = Json("""
        {
          "apiVersion": "allocation.agones.dev/v1",
          "kind": "GameServerAllocation",
          "status": {
            "state": "Allocated",
            "gameServerName": "lyra-elimination-abcde-xyz12",
            "address": "34.64.10.20",
            "nodeName": "gke-pool-1",
            "ports": [
              { "name": "metrics", "port": 7100 },
              { "name": "default", "port": 7042 }
            ]
          }
        }
        """);

        var result = AgonesAllocationResponseParser.Parse(response, "default");

        Assert.Equal(AllocationStatus.Allocated, result.Status);
        Assert.Equal(new AllocatedGameServer("lyra-elimination-abcde-xyz12", "34.64.10.20", 7042, "gke-pool-1"), result.GameServer);
    }

    [Fact]
    public void Falls_back_to_first_port_when_name_not_found()
    {
        var response = Json("""
        { "status": { "state": "Allocated", "gameServerName": "gs", "address": "1.2.3.4", "ports": [ { "name": "gameport", "port": 7001 } ] } }
        """);

        Assert.Equal(7001, AgonesAllocationResponseParser.Parse(response, "default").GameServer!.Port);
    }

    [Fact]
    public void UnAllocated_means_no_capacity()
    {
        var result = AgonesAllocationResponseParser.Parse(Json("""{ "status": { "state": "UnAllocated" } }"""), "default");
        Assert.Equal(AllocationStatus.NoCapacity, result.Status);
    }

    [Theory]
    [InlineData("""{ "status": { "state": "Contention" } }""")]
    [InlineData("""{ "status": { "state": "Allocated", "gameServerName": "gs" } }""")]
    [InlineData("""{ "spec": {} }""")]
    public void Contention_or_malformed_response_is_a_retryable_error(string json)
    {
        Assert.Equal(AllocationStatus.Error, AgonesAllocationResponseParser.Parse(Json(json), "default").Status);
    }

    [Fact]
    public void Request_body_matches_GameServerAllocation_schema()
    {
        var request = new AllocationRequest(
            "m1",
            "elimination",
            new Dictionary<string, string> { ["agones.dev/fleet"] = "lyra-elimination" },
            new Dictionary<string, string> { ["matchmaker/match-id"] = "m1" },
            new Dictionary<string, string> { ["quilkin.dev/tokens"] = "dG9rZW4x,dG9rZW4y" });

        var json = JsonSerializer.SerializeToElement(AgonesGameServerAllocator.BuildRequestBody(request));

        Assert.Equal("allocation.agones.dev/v1", json.GetProperty("apiVersion").GetString());
        Assert.Equal("GameServerAllocation", json.GetProperty("kind").GetString());
        var spec = json.GetProperty("spec");
        Assert.Equal("lyra-elimination", spec.GetProperty("selectors")[0].GetProperty("matchLabels").GetProperty("agones.dev/fleet").GetString());
        Assert.Equal("m1", spec.GetProperty("metadata").GetProperty("labels").GetProperty("matchmaker/match-id").GetString());
        Assert.Equal("dG9rZW4x,dG9rZW4y", spec.GetProperty("metadata").GetProperty("annotations").GetProperty("quilkin.dev/tokens").GetString());
    }
}
