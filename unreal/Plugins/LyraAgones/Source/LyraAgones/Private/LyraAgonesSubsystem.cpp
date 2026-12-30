#include "LyraAgonesSubsystem.h"

#include "AgonesSubsystem.h"
#include "Engine/GameInstance.h"
#include "Engine/World.h"
#include "GameFramework/GameModeBase.h"
#include "GameFramework/GameStateBase.h"
#include "GameFramework/OnlineReplStructs.h"
#include "GameModes/LyraExperienceManagerComponent.h"
#include "LyraAgonesLog.h"
#include "TimerManager.h"
#include "UObject/UObjectGlobals.h"

#include UE_INLINE_GENERATED_CPP_BY_NAME(LyraAgonesSubsystem)

namespace
{
	constexpr float EmptyCheckIntervalSeconds = 5.0f;

	/** 할당된 서버에 이 시간 동안 아무도 없으면 종료한다. 맵을 읽고 접속하는 시간과, 끊겼다가 다시 접속하는 시간을 준다. */
	constexpr float EmptyTimeoutSeconds = 60.0f;
}

bool ULyraAgonesSubsystem::ShouldCreateSubsystem(UObject* Outer) const
{
	// 에디터의 -server 실행과 패키징된 LyraServer 모두에서 true.
	return IsRunningDedicatedServer() && Super::ShouldCreateSubsystem(Outer);
}

void ULyraAgonesSubsystem::Initialize(FSubsystemCollectionBase& Collection)
{
	Super::Initialize(Collection);

	UAgonesSubsystem* Agones = Collection.InitializeDependency<UAgonesSubsystem>();
	Agones->ConnectedDelegate.AddDynamic(this, &ThisClass::HandleConnected);

	// 이 시점에는 맵이 없다. 맵이 열려 GameState가 생기면 Experience 로드 완료를 기다린다.
	FWorldDelegates::OnWorldInitializedActors.AddUObject(this, &ThisClass::HandleWorldInitializedActors);
	FCoreUObjectDelegates::PostLoadMapWithWorld.AddUObject(this, &ThisClass::HandleMapLoaded);
}

void ULyraAgonesSubsystem::Deinitialize()
{
	FGameModeEvents::OnGameModePreLoginEvent().RemoveAll(this);
	FCoreUObjectDelegates::PostLoadMapWithWorld.RemoveAll(this);
	FWorldDelegates::OnWorldInitializedActors.RemoveAll(this);

	Super::Deinitialize();
}

void ULyraAgonesSubsystem::HandleWorldInitializedActors(const FActorsInitializedParams& Params)
{
	const AGameStateBase* GameState = Params.World->GetGameState();
	if (bReadyRequested || Params.World->GetGameInstance() != GetGameInstance() || !GameState)
	{
		return;
	}

	if (ULyraExperienceManagerComponent* Experience = GameState->FindComponentByClass<ULyraExperienceManagerComponent>())
	{
		Experience->CallOrRegister_OnExperienceLoaded(
			FOnLyraExperienceLoaded::FDelegate::CreateUObject(this, &ThisClass::HandleExperienceLoaded));
	}
}

void ULyraAgonesSubsystem::HandleExperienceLoaded(const ULyraExperienceDefinition* Experience)
{
	if (bReadyRequested)
	{
		return;
	}
	bReadyRequested = true;

	// SDK 서버가 응답할 때까지 5초마다 확인하고, 응답하면 Ready를 보낸다.
	UE_LOG(LogLyraAgones, Log, TEXT("Experience loaded, connecting to the Agones SDK server"));
	GetGameInstance()->GetSubsystem<UAgonesSubsystem>()->Connect();
}

void ULyraAgonesSubsystem::HandleConnected(const FGameServerResponse& GameServer)
{
	UE_LOG(LogLyraAgones, Log, TEXT("Ready sent (GameServer %s)"), *GameServer.ObjectMeta.Name);

	// 이제부터 명단에 있는 플레이어만 받는다. SDK 서버 없이 직접 띄운 서버는 여기까지 오지 않으므로 아무나 접속할 수 있다.
	FGameModeEvents::OnGameModePreLoginEvent().AddUObject(this, &ThisClass::HandlePreLogin);

	FGameServerDelegate OnChanged;
	OnChanged.BindDynamic(this, &ThisClass::HandleGameServerChanged);
	GetGameInstance()->GetSubsystem<UAgonesSubsystem>()->WatchGameServer(OnChanged);
}

void ULyraAgonesSubsystem::HandleGameServerChanged(const FGameServerResponse& GameServer)
{
	// 할당된 뒤에도 GameServer가 바뀔 때마다 불리므로 처음 한 번만 처리한다.
	if (bAllocated || GameServer.Status.State != TEXT("Allocated"))
	{
		return;
	}
	bAllocated = true;

	// 매치메이커(engine.go)가 할당을 요청할 때 붙인 값. 명단은 플레이어 ID를 쉼표로 이은 문자열이다.
	const TMap<FString, FString>& Annotations = GameServer.ObjectMeta.Annotations;
	const FString Players = Annotations.FindRef(TEXT("matchmaker/players"));
	Players.ParseIntoArray(AllowedPlayers, TEXT(","));

	UE_LOG(LogLyraAgones, Log, TEXT("Allocated for match %s, %d players: %s"),
		*Annotations.FindRef(TEXT("matchmaker/match-id")), AllowedPlayers.Num(), *Players);

	GetGameInstance()->GetTimerManager().SetTimer(EmptyCheckTimer, this, &ThisClass::CheckEmpty, EmptyCheckIntervalSeconds, true);
}

void ULyraAgonesSubsystem::HandlePreLogin(AGameModeBase* GameMode, const FUniqueNetIdRepl& NewPlayer, FString& ErrorMessage)
{
	// 클라이언트(LyraMatchmaking)는 매칭을 요청할 때도 이 ID를 보낸다.
	const FString PlayerId = NewPlayer.ToString();
	if (ErrorMessage.IsEmpty() && !AllowedPlayers.Contains(PlayerId))
	{
		UE_LOG(LogLyraAgones, Warning, TEXT("Rejected player %s: not in this match"), *PlayerId);
		ErrorMessage = TEXT("You are not in this match.");
	}
}

void ULyraAgonesSubsystem::HandleMapLoaded(UWorld* World)
{
	// 맵을 옮기기 시작할 때 요청하면, 옮기는 도중에 SIGTERM을 받아 Lyra 코드에서 Signal 11로 죽는다.
	if (bAllocated)
	{
		RequestShutdown(TEXT("match ended"));
	}
}

void ULyraAgonesSubsystem::CheckEmpty()
{
	// 데디서버의 PlayerController는 접속한 플레이어뿐이다. 봇은 AIController라 세지 않는다.
	if (GetWorld()->GetNumPlayerControllers() > 0)
	{
		EmptySeconds = 0.0f;
		return;
	}

	EmptySeconds += EmptyCheckIntervalSeconds;
	if (EmptySeconds >= EmptyTimeoutSeconds)
	{
		// 타이머를 끄지 않는다. 요청이 실패해도 다음 검사 때 다시 보낸다.
		RequestShutdown(TEXT("no players"));
	}
}

void ULyraAgonesSubsystem::RequestShutdown(const TCHAR* Reason)
{
	UE_LOG(LogLyraAgones, Log, TEXT("Requesting shutdown: %s"), Reason);
	GetGameInstance()->GetSubsystem<UAgonesSubsystem>()->Shutdown({}, {});
}
