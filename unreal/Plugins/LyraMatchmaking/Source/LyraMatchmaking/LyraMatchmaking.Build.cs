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
			"Slate",
			"SlateCore",
		});

		// M6에서 추가 예정:
		//   "PacketHandler"                 - Quilkin 토큰을 붙이는 HandlerComponent
	}
}
