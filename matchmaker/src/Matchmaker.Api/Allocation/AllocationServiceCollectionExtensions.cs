using k8s;

namespace Matchmaker.Api.Allocation;

public static class AllocationServiceCollectionExtensions
{
    public static IServiceCollection AddGameServerAllocation(this IServiceCollection services, IConfiguration configuration)
    {
        var section = configuration.GetSection(AllocationOptions.SectionName);
        services.AddOptions<AllocationOptions>().Bind(section);

        var mode = section.GetValue(nameof(AllocationOptions.Mode), AllocatorMode.Fake);
        if (mode == AllocatorMode.Agones)
        {
            // 클러스터 안에서는 ServiceAccount 토큰, 밖에서는 ~/.kube/config(KUBECONFIG)를 쓴다.
            services.AddSingleton<IKubernetes>(_ => new Kubernetes(KubernetesClientConfiguration.BuildDefaultConfig()));
            services.AddSingleton<IGameServerAllocator, AgonesGameServerAllocator>();
        }
        else
        {
            services.AddSingleton<IGameServerAllocator, FakeGameServerAllocator>();
        }

        return services;
    }
}
