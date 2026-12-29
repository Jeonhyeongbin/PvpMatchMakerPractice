using UnrealBuildTool;

public class LyraAgones : ModuleRules
{
	public LyraAgones(ReadOnlyTargetRules Target) : base(Target)
	{
		PCHUsage = PCHUsageMode.UseExplicitOrSharedPCHs;

		PublicDependencyModuleNames.AddRange(new[]
		{
			"Core",
			"CoreUObject",
			"Engine",
		});

		PrivateDependencyModuleNames.AddRange(new[]
		{
			"Agones",              // Agones 공식 UE 플러그인 (Plugins/ThirdParty/Agones)
			"CoreOnline",          // 접속하는 플레이어의 ID (FUniqueNetIdRepl)
			"LyraGame",            // Experience 로드 완료 시점
			"ModularGameplay",     // ULyraExperienceManagerComponent의 부모 클래스
			"CommonLoadingScreen",
		});
	}
}
