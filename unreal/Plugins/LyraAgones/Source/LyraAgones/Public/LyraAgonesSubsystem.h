#pragma once

#include "Subsystems/GameInstanceSubsystem.h"

#include "LyraAgonesSubsystem.generated.h"

class AGameModeBase;
class ULyraExperienceDefinition;
struct FActorsInitializedParams;
struct FGameServerResponse;
struct FUniqueNetIdRepl;

/**
 * 데디서버에서만 생성되는 Agones 연동 서브시스템.
 * SDK 서버와의 통신은 Agones 공식 플러그인(UAgonesSubsystem)이 맡고, 여기서는 언제 부를지를 정한다.
 *
 *  - Health: 공식 플러그인이 10초마다 스스로 보낸다.
 *  - Ready: 첫 맵의 Experience 로드가 끝나면 한 번 보낸다.
 *  - 할당 감지: GameServer가 Allocated로 바뀌면 매치메이커가 붙인 플레이어 명단을 읽어 보관한다.
 *  - 플레이어 확인: 명단에 없는 플레이어의 접속을 거부한다. 할당되기 전에는 명단이 비어 있어 모두 거부한다.
 *
 * 구현 예정:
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

	/** GameServer가 바뀔 때마다 불린다. 구독을 시작할 때도 지금 상태로 한 번 불린다. */
	UFUNCTION()
	void HandleGameServerChanged(const FGameServerResponse& GameServer);

	/** 접속을 받아들이기 직전에 불린다. ErrorMessage를 채우면 엔진이 접속을 거부한다. */
	void HandlePreLogin(AGameModeBase* GameMode, const FUniqueNetIdRepl& NewPlayer, FString& ErrorMessage);

	/** Ready는 한 번만 보낸다. 할당된 뒤에 다시 보내면 Agones가 이 서버를 빈 서버로 되돌린다. */
	bool bReadyRequested = false;

	bool bAllocated = false;

	/** 이 매치에 들어올 플레이어의 ID. 할당되기 전에는 비어 있다. */
	TArray<FString> AllowedPlayers;
};
