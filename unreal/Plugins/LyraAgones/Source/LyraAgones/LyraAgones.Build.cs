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

		// C단계에서 추가 예정:
		//   "Agones"    - Agones UE SDK 플러그인 (Plugins/ThirdParty/Agones)
		//   "LyraGame"  - 게임 페이즈/플레이어 이벤트 연동
	}
}
