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
		});

		// B단계에서 추가 예정:
		//   "HTTP", "Json", "JsonUtilities" - 매치메이커 REST 호출
		// E단계에서 추가 예정:
		//   "PacketHandler"                 - Quilkin 토큰을 붙이는 HandlerComponent
	}
}
