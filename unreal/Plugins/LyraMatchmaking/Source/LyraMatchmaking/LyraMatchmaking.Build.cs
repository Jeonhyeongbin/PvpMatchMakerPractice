using UnrealBuildTool;

public class LyraMatchmaking : ModuleRules
{
	public LyraMatchmaking(ReadOnlyTargetRules Target) : base(Target)
	{
		PCHUsage = PCHUsageMode.UseExplicitOrSharedPCHs;

		PublicDependencyModuleNames.AddRange(new[]
		{
			"Core",
			"CoreUObject",
			"Engine",
			"HTTP",
			"UMG",
		});

		PrivateDependencyModuleNames.AddRange(new[]
		{
			"CoreOnline",          // 플레이어의 ID (FUniqueNetIdRepl)
			"EngineSettings",
			"Json",
			"Quilkin",             // 패킷 끝에 토큰을 붙인다 (Plugins/ThirdParty/Quilkin)
			"Slate",
			"SlateCore",
		});
	}
}
