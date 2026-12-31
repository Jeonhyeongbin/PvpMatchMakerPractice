#pragma once

#include "Interfaces/IHttpRequest.h"
#include "Subsystems/GameInstanceSubsystem.h"

#include "LyraAgonesSubsystem.generated.h"

class AGameModeBase;
class ULyraExperienceDefinition;
struct FActorsInitializedParams;
struct FGameplayTag;
struct FGameServerResponse;
struct FLyraVerbMessage;
struct FUniqueNetIdRepl;

/** 매치 하나에서 플레이어 한 명이 낸 결과. 끝까지 남지 않은 플레이어는 bWon이 false로 남아 패배가 된다. */
struct FPlayerResult
{
	bool bWon = false;
	int32 Eliminations = 0;
	int32 Deaths = 0;
	float DamageDealt = 0.0f;
	float DamageTaken = 0.0f;
};

/**
 * 데디서버에서만 생성되는 Agones 연동 서브시스템.
 * SDK 서버와의 통신은 Agones 공식 플러그인(UAgonesSubsystem)이 맡고, 여기서는 언제 부를지를 정한다.
 *
 *  - Health: 공식 플러그인이 10초마다 스스로 보낸다.
 *  - Ready: 첫 맵의 Experience 로드가 끝나면 한 번 보낸다.
 *  - 할당 감지: GameServer가 Allocated로 바뀌면 매치메이커가 붙인 플레이어 명단을 읽어 보관한다.
 *  - 매치 시작: 할당되면 맵을 다시 열어 매치를 처음부터 시작한다.
 *  - 플레이어 확인: 명단에 없는 플레이어의 접속을 거부한다. 할당되기 전에는 명단이 비어 있어 모두 거부한다.
 *  - 매치 결과: 매치가 끝나거나 모두 나가면 플레이어별 처치, 죽음, 피해량, 승패를 전적 서비스로 보낸다. 중간에 나간 플레이어는 패배다.
 *  - Shutdown: 매치가 끝나거나, 할당된 서버에 한동안 아무도 없으면 보낸다. Agones가 이 서버를 지우고 새 서버를 띄운다.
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

	/** 맵을 옮기기 직전에 불린다. 플레이어와 팀의 점수가 남아 있는 마지막 시점이다. */
	void HandleTravelStart(UWorld* World, const FString& LevelName);

	/** 플레이어가 나갈 때 불린다. Lyra가 점수를 지우기 직전이다. */
	void HandleLogout(AGameModeBase* GameMode, AController* Exiting);

	/** 누군가 피해를 받을 때마다, 체력이 깎이기 직전에 불린다. */
	void HandleDamage(FGameplayTag Channel, const FLyraVerbMessage& Message);

	/** 명단에 없는 플레이어(봇)면 nullptr. */
	FPlayerResult* FindOrAddResult(const APlayerState* PlayerState);

	/** 플레이어의 지금 처치와 죽음 점수를 결과에 더한다. 명단에 없는 플레이어면 nullptr. */
	FPlayerResult* AddScore(const APlayerState* PlayerState);

	/** 매치마다 한 번만 보낸다. 다시 부르면 아무 일도 하지 않는다. */
	void SendMatchResult(const UWorld& World);
	void HandleResultResponse(FHttpRequestPtr Request, FHttpResponsePtr Response, bool bConnected);

	/** 맵을 다 열었을 때 불린다. 할당된 뒤 처음이면 매치가 시작된 것이고, 그다음은 끝난 것이다(Lyra는 매치가 끝나면 맵을 다시 연다). */
	void HandleMapLoaded(UWorld* World);

	/** 할당된 뒤 주기적으로 불린다. 아무도 접속하지 않은 경우와 모두 나간 경우를 함께 처리한다. */
	void CheckEmpty();

	void RequestShutdown(const TCHAR* Reason);

	/** Ready는 한 번만 보낸다. 할당된 뒤에 다시 보내면 Agones가 이 서버를 빈 서버로 되돌린다. */
	bool bReadyRequested = false;

	bool bAllocated = false;

	/** 할당된 플레이어들의 매치가 시작됐다. 할당되기 전에 빈 서버에서 돌던 매치는 세지 않는다. */
	bool bMatchStarted = false;

	/** 매치가 끝나고 맵까지 다시 열었거나, 모두 나갔다. 결과 전송이 끝나는 대로 종료한다. */
	bool bMatchEnded = false;

	/** 매치 결과를 보내고 응답을 기다리는 중이다. */
	bool bSendingResult = false;

	bool bResultSent = false;

	FString MatchId;
	FString MatchGameMode;

	/** 이 매치에 들어올 플레이어의 ID. 할당되기 전에는 비어 있다. */
	TArray<FString> AllowedPlayers;

	/** 플레이어 ID별 결과. 피해량은 피해가 날 때마다, 처치와 죽음은 플레이어가 나갈 때(남은 플레이어는 결과를 보낼 때) 더한다. */
	TMap<FString, FPlayerResult> Results;

	FTimerHandle EmptyCheckTimer;

	/** 아무도 없는 상태로 지난 시간(초). 한 명이라도 있으면 0으로 돌아간다. */
	float EmptySeconds = 0.0f;
};
