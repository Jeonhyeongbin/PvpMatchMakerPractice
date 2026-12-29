#pragma once

#include "Subsystems/GameInstanceSubsystem.h"

#include "LyraAgonesSubsystem.generated.h"

class ULyraExperienceDefinition;
struct FActorsInitializedParams;
struct FGameServerResponse;

/**
 * 데디서버에서만 생성되는 Agones 연동 서브시스템.
 * SDK 서버와의 통신은 Agones 공식 플러그인(UAgonesSubsystem)이 맡고, 여기서는 언제 부를지를 정한다.
 *
 *  - Health: 공식 플러그인이 10초마다 스스로 보낸다.
 *  - Ready: 첫 맵의 Experience 로드가 끝나면 한 번 보낸다.
 *
 * 구현 예정:
 *  - 할당되면 GameServer 어노테이션(matchmaker/players)을 읽어 허용 플레이어 목록 보관 (C-2)
 *  - 허용 목록에 없는 플레이어 거부 (C-3)
 *  - 매치 종료, 모든 플레이어 이탈, 할당 뒤 아무도 접속하지 않을 때 Shutdown (C-4)
 */
UCLASS()
class LYRAAGONES_API ULyraAgonesSubsystem : public UGameInstanceSubsystem
{
	GENERATED_BODY()

public:
	virtual bool ShouldCreateSubsystem(UObject* Outer) const override;
	virtual void Initialize(FSubsystemCollectionBase& Collection) override;
	virtual void Deinitialize() override;

private:
	void HandleWorldInitializedActors(const FActorsInitializedParams& Params);
	void HandleExperienceLoaded(const ULyraExperienceDefinition* Experience);

	UFUNCTION()
	void HandleConnected(const FGameServerResponse& GameServer);

	/** Ready는 한 번만 보낸다. 할당된 뒤에 다시 보내면 Agones가 이 서버를 빈 서버로 되돌린다. */
	bool bReadyRequested = false;
};
