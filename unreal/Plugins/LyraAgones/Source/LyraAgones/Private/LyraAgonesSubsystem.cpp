#include "LyraAgonesSubsystem.h"

#include "AbilitySystem/Attributes/LyraHealthSet.h"
#include "AbilitySystem/LyraAbilitySystemComponent.h"
#include "AgonesSubsystem.h"
#include "Engine/GameInstance.h"
#include "Engine/World.h"
#include "GameFramework/GameModeBase.h"
#include "GameFramework/GameStateBase.h"
#include "GameFramework/GameplayMessageSubsystem.h"
#include "GameFramework/OnlineReplStructs.h"
#include "GameModes/LyraExperienceManagerComponent.h"
#include "GameplayTagContainer.h"
#include "HttpModule.h"
#include "Interfaces/IHttpResponse.h"
#include "LyraAgonesLog.h"
#include "Messages/LyraVerbMessage.h"
#include "Messages/LyraVerbMessageHelpers.h"
#include "Player/LyraPlayerState.h"
#include "Policies/CondensedJsonPrintPolicy.h"
#include "Serialization/JsonWriter.h"
#include "Teams/LyraTeamSubsystem.h"
#include "TimerManager.h"
#include "UObject/UObjectGlobals.h"

#include UE_INLINE_GENERATED_CPP_BY_NAME(LyraAgonesSubsystem)

namespace
{
	constexpr float EmptyCheckIntervalSeconds = 5.0f;

	/** 할당된 서버에 이 시간 동안 아무도 없으면 종료한다. 맵을 읽고 접속하는 시간과, 끊겼다가 다시 접속하는 시간을 준다. */
	constexpr float EmptyTimeoutSeconds = 60.0f;

	/** 전적 서비스의 응답을 기다리는 시간. 이 시간이 지나면 결과를 포기하고 종료한다. */
	constexpr float ResultTimeoutSeconds = 5.0f;

	/** ShooterCore의 팀 데스매치가 플레이어와 팀에 함께 쌓는 점수다. 매치도 이 팀 점수로 끝난다. */
	FGameplayTag EliminationsTag() { return FGameplayTag::RequestGameplayTag(TEXT("ShooterGame.Score.Eliminations")); }
	FGameplayTag DeathsTag() { return FGameplayTag::RequestGameplayTag(TEXT("ShooterGame.Score.Deaths")); }

	/** 아직 남아 있는 팀 가운데 점수가 가장 높은 팀. 동점이면 INDEX_NONE. 모두 나간 팀은 점수가 높아도 이기지 못한다. */
	int32 FindWinningTeam(const UWorld& World)
	{
		TSet<int32> RemainingTeams;
		for (const APlayerState* PlayerState : World.GetGameState()->PlayerArray)
		{
			RemainingTeams.Add(CastChecked<ALyraPlayerState>(PlayerState)->GetTeamId());
		}

		const ULyraTeamSubsystem* Teams = World.GetSubsystem<ULyraTeamSubsystem>();
		int32 WinningTeam = INDEX_NONE;
		int32 BestScore = -1;
		for (const int32 TeamId : RemainingTeams)
		{
			const int32 Score = Teams->GetTeamTagStackCount(TeamId, EliminationsTag());
			if (Score > BestScore)
			{
				WinningTeam = TeamId;
				BestScore = Score;
			}
			else if (Score == BestScore)
			{
				WinningTeam = INDEX_NONE;
			}
		}
		return WinningTeam;
	}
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
	FWorldDelegates::OnSeamlessTravelStart.AddUObject(this, &ThisClass::HandleTravelStart);
	FCoreUObjectDelegates::PostLoadMapWithWorld.AddUObject(this, &ThisClass::HandleMapLoaded);
}

void ULyraAgonesSubsystem::Deinitialize()
{
	FGameModeEvents::OnGameModeLogoutEvent().RemoveAll(this);
	FGameModeEvents::OnGameModePreLoginEvent().RemoveAll(this);
	FCoreUObjectDelegates::PostLoadMapWithWorld.RemoveAll(this);
	FWorldDelegates::OnSeamlessTravelStart.RemoveAll(this);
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
	FGameModeEvents::OnGameModeLogoutEvent().AddUObject(this, &ThisClass::HandleLogout);
	GetGameInstance()->GetSubsystem<UGameplayMessageSubsystem>()->RegisterListener(TAG_Lyra_Damage_Message, this, &ThisClass::HandleDamage);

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
	MatchId = Annotations.FindRef(TEXT("matchmaker/match-id"));
	MatchGameMode = GameServer.ObjectMeta.Labels.FindRef(TEXT("matchmaker/game-mode"));

	UE_LOG(LogLyraAgones, Log, TEXT("Allocated for match %s, %d players: %s"),
		*MatchId, AllowedPlayers.Num(), *Players);

	GetGameInstance()->GetTimerManager().SetTimer(EmptyCheckTimer, this, &ThisClass::CheckEmpty, EmptyCheckIntervalSeconds, true);

	// Lyra는 플레이어가 없어도 매치를 시작하고, 제한 시간이 지나면 끝낸다. 플레이어가 끝나 가는 매치에
	// 들어오지 않게 맵을 다시 열어 처음부터 시작한다. 마침 맵을 옮기던 중이면 엔진이 이 호출을 무시하고, 지금 열리는 맵이 새 매치가 된다.
	GetWorld()->ServerTravel(TEXT("?SeamlessTravel"));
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

void ULyraAgonesSubsystem::HandleTravelStart(UWorld* World, const FString& LevelName)
{
	if (bMatchStarted && World == GetWorld())
	{
		SendMatchResult(*World);
	}
}

void ULyraAgonesSubsystem::HandleLogout(AGameModeBase* GameMode, AController* Exiting)
{
	if (const FPlayerResult* Result = AddScore(Exiting->PlayerState))
	{
		UE_LOG(LogLyraAgones, Log, TEXT("Player %s left: %d eliminations, %d deaths"),
			*Exiting->PlayerState->GetUniqueId().ToString(), Result->Eliminations, Result->Deaths);
	}
}

void ULyraAgonesSubsystem::HandleDamage(FGameplayTag Channel, const FLyraVerbMessage& Message)
{
	// 다른 플레이어가 준 피해만 센다. 맵 밖으로 떨어지는 것처럼 스스로 입은 피해는 세지 않는다.
	const APlayerState* Attacker = ULyraVerbMessageHelpers::GetPlayerStateFromObject(Message.Instigator);
	const ALyraPlayerState* Target = Cast<ALyraPlayerState>(Message.Target);
	if (!Attacker || !Target || Attacker == Target)
	{
		return;
	}

	// 메시지에는 무기의 피해량이 그대로 온다. 체력이 10 남은 플레이어가 30을 맞으면 10만 센다.
	const float Health = Target->GetLyraAbilitySystemComponent()->GetNumericAttribute(ULyraHealthSet::GetHealthAttribute());
	const float Damage = FMath::Min(static_cast<float>(Message.Magnitude), Health);

	if (FPlayerResult* Result = FindOrAddResult(Attacker))
	{
		Result->DamageDealt += Damage;
	}
	if (FPlayerResult* Result = FindOrAddResult(Target))
	{
		Result->DamageTaken += Damage;
	}
}

FPlayerResult* ULyraAgonesSubsystem::FindOrAddResult(const APlayerState* PlayerState)
{
	const FString PlayerId = PlayerState ? PlayerState->GetUniqueId().ToString() : FString();
	return AllowedPlayers.Contains(PlayerId) ? &Results.FindOrAdd(PlayerId) : nullptr;
}

FPlayerResult* ULyraAgonesSubsystem::AddScore(const APlayerState* PlayerState)
{
	FPlayerResult* Result = FindOrAddResult(PlayerState);
	if (Result)
	{
		// 나갔다가 다시 들어온 플레이어는 점수가 0부터 다시 쌓이므로, 덮어쓰지 않고 더한다.
		const ALyraPlayerState* Player = CastChecked<ALyraPlayerState>(PlayerState);
		Result->Eliminations += Player->GetStatTagStackCount(EliminationsTag());
		Result->Deaths += Player->GetStatTagStackCount(DeathsTag());
	}
	return Result;
}

void ULyraAgonesSubsystem::SendMatchResult(const UWorld& World)
{
	if (bResultSent)
	{
		return;
	}
	bResultSent = true;

	const FString RecordUrl = FPlatformMisc::GetEnvironmentVariable(TEXT("RECORD_URL"));
	if (RecordUrl.IsEmpty())
	{
		UE_LOG(LogLyraAgones, Warning, TEXT("RECORD_URL is not set, the match result is not saved"));
		return;
	}

	const int32 WinningTeam = FindWinningTeam(World);
	for (const APlayerState* PlayerState : World.GetGameState()->PlayerArray)
	{
		if (FPlayerResult* Result = AddScore(PlayerState))
		{
			Result->bWon = WinningTeam != INDEX_NONE && CastChecked<ALyraPlayerState>(PlayerState)->GetTeamId() == WinningTeam;
		}
	}
	if (Results.IsEmpty())
	{
		UE_LOG(LogLyraAgones, Log, TEXT("Nobody joined, there is no match result to save"));
		return;
	}

	// 필드 이름은 proto/record/v1/record.proto의 SaveMatchRequest를 따른다.
	FString Body;
	const auto Json = TJsonWriterFactory<TCHAR, TCondensedJsonPrintPolicy<TCHAR>>::Create(&Body);
	Json->WriteObjectStart();
	Json->WriteValue(TEXT("matchId"), MatchId);
	Json->WriteValue(TEXT("gameMode"), MatchGameMode);
	Json->WriteArrayStart(TEXT("players"));
	for (const auto& [PlayerId, Result] : Results)
	{
		Json->WriteObjectStart();
		Json->WriteValue(TEXT("playerId"), PlayerId);
		Json->WriteValue(TEXT("won"), Result.bWon);
		Json->WriteValue(TEXT("eliminations"), Result.Eliminations);
		Json->WriteValue(TEXT("deaths"), Result.Deaths);
		Json->WriteValue(TEXT("damageDealt"), FMath::RoundToInt32(Result.DamageDealt));
		Json->WriteValue(TEXT("damageTaken"), FMath::RoundToInt32(Result.DamageTaken));
		Json->WriteObjectEnd();
	}
	Json->WriteArrayEnd();
	Json->WriteObjectEnd();
	Json->Close();

	// 저장하지 못해도 로그에는 결과가 남는다.
	UE_LOG(LogLyraAgones, Log, TEXT("Sending match result: %s"), *Body);
	bSendingResult = true;

	const TSharedRef<IHttpRequest> Request = FHttpModule::Get().CreateRequest();
	Request->SetVerb(TEXT("POST"));
	Request->SetURL(RecordUrl + TEXT("/v1/matches"));
	Request->SetHeader(TEXT("Content-Type"), TEXT("application/json"));
	Request->SetContentAsString(Body);
	Request->SetTimeout(ResultTimeoutSeconds);
	Request->OnProcessRequestComplete().BindUObject(this, &ThisClass::HandleResultResponse);
	Request->ProcessRequest();
}

void ULyraAgonesSubsystem::HandleResultResponse(FHttpRequestPtr Request, FHttpResponsePtr Response, bool bConnected)
{
	if (bConnected && Response.IsValid() && Response->GetResponseCode() == EHttpResponseCodes::Ok)
	{
		UE_LOG(LogLyraAgones, Log, TEXT("Match result saved"));
	}
	else
	{
		UE_LOG(LogLyraAgones, Error, TEXT("Could not save the match result: %s"),
			Response.IsValid() ? *FString::Printf(TEXT("%d %s"), Response->GetResponseCode(), *Response->GetContentAsString()) : TEXT("no response"));
	}

	bSendingResult = false;
	if (bMatchEnded)
	{
		RequestShutdown(TEXT("match ended"));
	}
}

void ULyraAgonesSubsystem::HandleMapLoaded(UWorld* World)
{
	if (!bAllocated)
	{
		return;
	}
	if (!bMatchStarted)
	{
		UE_LOG(LogLyraAgones, Log, TEXT("Match started"));
		bMatchStarted = true;
		return;
	}

	// 맵을 옮기기 시작할 때 요청하면, 옮기는 도중에 SIGTERM을 받아 Lyra 코드에서 Signal 11로 죽는다.
	bMatchEnded = true;
	if (!bSendingResult)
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
		// 나간 플레이어들의 결과를 보내고, 응답이 오면 종료한다.
		bMatchEnded = true;
		SendMatchResult(*GetWorld());

		// 타이머를 끄지 않는다. 종료 요청이 실패해도 다음 검사 때 다시 보낸다.
		if (!bSendingResult)
		{
			RequestShutdown(TEXT("no players"));
		}
	}
}

void ULyraAgonesSubsystem::RequestShutdown(const TCHAR* Reason)
{
	UE_LOG(LogLyraAgones, Log, TEXT("Requesting shutdown: %s"), Reason);
	GetGameInstance()->GetSubsystem<UAgonesSubsystem>()->Shutdown({}, {});
}
