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
			"AIModule",            // 팀 ID 타입 (FGenericTeamId)
			"Agones",              // Agones 공식 UE 플러그인 (Plugins/ThirdParty/Agones)
			"CoreOnline",          // 접속하는 플레이어의 ID (FUniqueNetIdRepl)
			"GameplayTags",        // 점수를 구분하는 태그
			"HTTP",                // 매치 결과를 전적 서비스로 보낸다
			"Json",
			"LyraGame",            // Experience 로드 완료 시점, 플레이어와 팀의 점수
			"ModularGameplay",     // ULyraExperienceManagerComponent의 부모 클래스
			"CommonLoadingScreen",
		});
	}
}
