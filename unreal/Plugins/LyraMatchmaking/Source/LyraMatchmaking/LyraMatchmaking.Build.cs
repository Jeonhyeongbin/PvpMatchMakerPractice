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
		});

		PrivateDependencyModuleNames.Add("Json");

		// M6에서 추가 예정:
		//   "PacketHandler"                 - Quilkin 토큰을 붙이는 HandlerComponent
	}
}
