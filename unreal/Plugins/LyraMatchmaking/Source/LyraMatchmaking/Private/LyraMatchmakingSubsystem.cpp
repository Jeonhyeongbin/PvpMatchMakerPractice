#include "LyraMatchmakingSubsystem.h"

#include "Algo/AllOf.h"
#include "Dom/JsonObject.h"
#include "Engine/GameInstance.h"
#include "Engine/LocalPlayer.h"
#include "Engine/World.h"
#include "GameFramework/OnlineReplStructs.h"
#include "GameFramework/PlayerController.h"
#include "HAL/IConsoleManager.h"
#include "HttpModule.h"
#include "Interfaces/IHttpResponse.h"
#include "LyraMatchmakingLog.h"
#include "Misc/Base64.h"
#include "Net/OnlineEngineInterface.h"
#include "QuilkinSettings.h"
#include "Serialization/JsonReader.h"
#include "Serialization/JsonSerializer.h"
#include "Serialization/JsonWriter.h"
#include "TimerManager.h"

#include UE_INLINE_GENERATED_CPP_BY_NAME(LyraMatchmakingSubsystem)

#define LOCTEXT_NAMESPACE "LyraMatchmaking"

namespace
{
	/** 조회가 하트비트다. 서버의 idleTimeout(30초)보다 충분히 짧게 둔다. */
	constexpr float PollIntervalSeconds = 2.0f;

	constexpr float RequestTimeoutSeconds = 10.0f;

	constexpr int32 MaxPlayerIdLength = 20;

	/** 아이디는 매치 명단(쉼표로 이은 문자열)과 전적 조회 주소에 그대로 들어간다. 그래서 영문 소문자와 숫자만 받는다. */
	bool IsValidPlayerId(const FString& Id)
	{
		return !Id.IsEmpty() && Id.Len() <= MaxPlayerIdLength && Algo::AllOf(Id, [](TCHAR C)
		{
			return (C >= TEXT('a') && C <= TEXT('z')) || (C >= TEXT('0') && C <= TEXT('9'));
		});
	}

	/** 응답 본문을 JSON으로 읽는다. JSON이 아니면 빈 객체를 돌려주므로 호출하는 쪽은 null을 검사하지 않아도 된다. */
	TSharedRef<FJsonObject> ParseBody(const FHttpResponsePtr& Response)
	{
		TSharedPtr<FJsonObject> Body;
		FJsonSerializer::Deserialize(TJsonReaderFactory<>::Create(Response->GetContentAsString()), Body);
		return Body.IsValid() ? Body.ToSharedRef() : MakeShared<FJsonObject>();
	}

	/** 409 응답의 google.rpc.ErrorInfo에서 이미 있는 티켓의 ID를 꺼낸다. 없으면 빈 문자열. */
	FString FindExistingTicketId(const FJsonObject& ErrorBody)
	{
		FString ExistingTicketId;
		const TArray<TSharedPtr<FJsonValue>>* Details = nullptr;
		if (ErrorBody.TryGetArrayField(TEXT("details"), Details))
		{
			for (const TSharedPtr<FJsonValue>& Detail : *Details)
			{
				const TSharedPtr<FJsonObject>* DetailObject = nullptr;
				const TSharedPtr<FJsonObject>* Metadata = nullptr;
				if (Detail->TryGetObject(DetailObject)
					&& (*DetailObject)->TryGetObjectField(TEXT("metadata"), Metadata)
					&& (*Metadata)->TryGetStringField(TEXT("existing_ticket_id"), ExistingTicketId))
				{
					break;
				}
			}
		}
		return ExistingTicketId;
	}

	ULyraMatchmakingSubsystem* FindSubsystem(const UWorld* World)
	{
		return World ? UGameInstance::GetSubsystem<ULyraMatchmakingSubsystem>(World->GetGameInstance()) : nullptr;
	}

	FAutoConsoleCommandWithWorldAndArgs MatchmakeCommand(
		TEXT("Matchmake"),
		TEXT("Joins the matchmaking queue. Usage: Matchmake <gameMode> <playerId>"),
		FConsoleCommandWithWorldAndArgsDelegate::CreateLambda([](const TArray<FString>& Args, UWorld* World)
		{
			ULyraMatchmakingSubsystem* Subsystem = FindSubsystem(World);
			if (!Subsystem || Args.Num() != 2)
			{
				UE_LOG(LogLyraMatchmaking, Warning, TEXT("Usage: Matchmake <gameMode> <playerId> (game client only)"));
				return;
			}
			Subsystem->StartMatchmaking(Args[0], Args[1]);
		}));

	FAutoConsoleCommandWithWorld CancelMatchmakingCommand(
		TEXT("CancelMatchmaking"),
		TEXT("Leaves the matchmaking queue."),
		FConsoleCommandWithWorldDelegate::CreateLambda([](UWorld* World)
		{
			if (ULyraMatchmakingSubsystem* Subsystem = FindSubsystem(World))
			{
				Subsystem->CancelMatchmaking();
			}
		}));
}

bool ULyraMatchmakingSubsystem::ShouldCreateSubsystem(UObject* Outer) const
{
	// 에디터 바이너리로 -server 실행하면 ClientOnly 모듈도 로드되므로 여기서 한 번 더 거른다.
	return !IsRunningDedicatedServer() && Super::ShouldCreateSubsystem(Outer);
}

void ULyraMatchmakingSubsystem::Initialize(FSubsystemCollectionBase& Collection)
{
	Super::Initialize(Collection);
	UE_LOG(LogLyraMatchmaking, Log, TEXT("LyraMatchmaking subsystem initialized (gateway %s)"), *GatewayUrl);
}

void ULyraMatchmakingSubsystem::Deinitialize()
{
	StopMatchmaking(FText::GetEmpty());
	UE_LOG(LogLyraMatchmaking, Log, TEXT("LyraMatchmaking subsystem deinitialized"));
	Super::Deinitialize();
}

void ULyraMatchmakingSubsystem::StartMatchmaking(const FString& GameMode, const FString& InPlayerId)
{
	if (bMatchmaking)
	{
		UE_LOG(LogLyraMatchmaking, Warning, TEXT("Already matchmaking (ticket '%s')"), *TicketId);
		return;
	}

	// 대소문자만 다른 아이디가 다른 플레이어가 되지 않게 소문자로 맞춘다.
	const FString NewPlayerId = InPlayerId.TrimStartAndEnd().ToLower();
	if (!IsValidPlayerId(NewPlayerId))
	{
		UE_LOG(LogLyraMatchmaking, Warning, TEXT("Invalid player ID '%s'"), *InPlayerId);
		SetStatusMessage(FText::Format(LOCTEXT("InvalidPlayerId", "아이디를 영문과 숫자로 {0}자까지 입력하세요"), MaxPlayerIdLength));
		return;
	}

	ULocalPlayer* LocalPlayer = GetGameInstance()->GetFirstGamePlayer();
	const FUniqueNetIdRepl EngineId = LocalPlayer ? LocalPlayer->GetPreferredUniqueNetId() : FUniqueNetIdRepl();
	if (!EngineId.IsValid())
	{
		UE_LOG(LogLyraMatchmaking, Warning, TEXT("Cannot join the queue before Lyra has initialized the player"));
		SetStatusMessage(LOCTEXT("NotReady", "아직 준비 중입니다. 잠시 뒤 다시 시도하세요"));
		return;
	}

	// 접속할 때 엔진이 서버에 보내는 ID를 입력한 아이디로 바꾼다. 게임 서버는 이 값이 매치 명단에 있는 플레이어만 받는다.
	// Lyra가 메뉴에서 PC 단위로 만든 ID를 다시 넣으므로, 매칭할 때마다 바꾼다.
	PlayerId = NewPlayerId;
	LocalPlayer->SetCachedUniqueNetId(UOnlineEngineInterface::Get()->CreateUniquePlayerIdWrapper(PlayerId, EngineId.GetType()));

	bMatchmaking = true;
	SetStatusMessage(LOCTEXT("Joining", "매칭 요청 중..."));

	const TSharedRef<FJsonObject> Body = MakeShared<FJsonObject>();
	Body->SetStringField(TEXT("playerId"), PlayerId);
	Body->SetStringField(TEXT("gameMode"), GameMode);
	FString Content;
	FJsonSerializer::Serialize(Body, TJsonWriterFactory<>::Create(&Content));

	UE_LOG(LogLyraMatchmaking, Log, TEXT("Joining queue: %s (player %s)"), *GameMode, *PlayerId);
	const TSharedRef<IHttpRequest> Request = MakeRequest(TEXT("POST"), TEXT("/v1/tickets"));
	Request->SetHeader(TEXT("Content-Type"), TEXT("application/json"));
	Request->SetContentAsString(Content);
	Request->OnProcessRequestComplete().BindUObject(this, &ThisClass::HandleTicketCreated);
	Request->ProcessRequest();
}

TSharedRef<IHttpRequest> ULyraMatchmakingSubsystem::MakeRequest(const TCHAR* Verb, const FString& Path) const
{
	const TSharedRef<IHttpRequest> Request = FHttpModule::Get().CreateRequest();
	Request->SetVerb(Verb);
	Request->SetURL(GatewayUrl + Path);
	Request->SetTimeout(RequestTimeoutSeconds);
	return Request;
}

void ULyraMatchmakingSubsystem::HandleTicketCreated(FHttpRequestPtr Request, FHttpResponsePtr Response, bool bConnected)
{
	if (!bConnected || !Response.IsValid())
	{
		// 요청이 서버에 도착했을 수도 있다. 다시 참가하면 409로 그 티켓을 이어받으므로 여기서 다시 보내지 않는다.
		UE_LOG(LogLyraMatchmaking, Error, TEXT("Could not reach the gateway at %s"), *GatewayUrl);
		StopMatchmaking(LOCTEXT("Unreachable", "매칭 서버에 연결할 수 없습니다"));
		return;
	}

	const TSharedRef<FJsonObject> Body = ParseBody(Response);
	const int32 Code = Response->GetResponseCode();
	if (Code == EHttpResponseCodes::Ok)
	{
		const TSharedPtr<FJsonObject>* Ticket = nullptr;
		if (Body->TryGetObjectField(TEXT("ticket"), Ticket))
		{
			(*Ticket)->TryGetStringField(TEXT("ticketId"), TicketId);
		}
	}
	else if (Code == EHttpResponseCodes::Conflict)
	{
		TicketId = FindExistingTicketId(*Body);
	}

	if (TicketId.IsEmpty())
	{
		UE_LOG(LogLyraMatchmaking, Error, TEXT("Could not join the queue: HTTP %d %s"), Code, *Response->GetContentAsString());
		StopMatchmaking(LOCTEXT("JoinFailed", "매칭을 시작하지 못했습니다"));
		return;
	}

	UE_LOG(LogLyraMatchmaking, Log, TEXT("Ticket %s%s"), *TicketId, Code == EHttpResponseCodes::Conflict ? TEXT(" (already queued, resuming)") : TEXT(""));
	SetStatusMessage(LOCTEXT("Searching", "상대를 찾는 중..."));
	SchedulePoll();
}

void ULyraMatchmakingSubsystem::SchedulePoll()
{
	// 응답을 받은 뒤에 다음 조회를 건다. 반복 타이머로 두면 응답이 느릴 때 요청이 겹친다.
	// 게임 인스턴스의 타이머라 맵을 옮겨도 끊기지 않는다.
	GetGameInstance()->GetTimerManager().SetTimer(PollTimer, this, &ThisClass::PollTicket, PollIntervalSeconds, false);
}

void ULyraMatchmakingSubsystem::PollTicket()
{
	const TSharedRef<IHttpRequest> Request = MakeRequest(TEXT("GET"), TEXT("/v1/tickets/") + TicketId);
	Request->OnProcessRequestComplete().BindUObject(this, &ThisClass::HandleTicketPolled, TicketId);
	Request->ProcessRequest();
}

void ULyraMatchmakingSubsystem::HandleTicketPolled(FHttpRequestPtr Request, FHttpResponsePtr Response, bool bConnected, FString PolledTicketId)
{
	if (PolledTicketId != TicketId)
	{
		// 취소한 뒤에 늦게 도착한 응답이다. 처리하면 끝난 폴링이 다시 살아난다.
		return;
	}

	const int32 Code = bConnected && Response.IsValid() ? Response->GetResponseCode() : 0;
	if (Code == EHttpResponseCodes::NotFound)
	{
		UE_LOG(LogLyraMatchmaking, Warning, TEXT("Ticket %s no longer exists"), *TicketId);
		StopMatchmaking(LOCTEXT("NoMatch", "상대를 찾지 못했습니다"));
		return;
	}
	if (Code != EHttpResponseCodes::Ok)
	{
		UE_LOG(LogLyraMatchmaking, Warning, TEXT("Polling ticket %s failed (HTTP %d), will retry"), *TicketId, Code);
		SchedulePoll();
		return;
	}

	FString Status;
	FString FailureReason;
	FString Host;
	int32 Port = 0;
	FString RoutingToken;
	const TSharedRef<FJsonObject> Body = ParseBody(Response);
	const TSharedPtr<FJsonObject>* Ticket = nullptr;
	if (Body->TryGetObjectField(TEXT("ticket"), Ticket))
	{
		(*Ticket)->TryGetStringField(TEXT("status"), Status);
		(*Ticket)->TryGetStringField(TEXT("failureReason"), FailureReason);

		// 매칭되기 전에는 assignment가 null이다.
		const TSharedPtr<FJsonObject>* Assignment = nullptr;
		if ((*Ticket)->TryGetObjectField(TEXT("assignment"), Assignment))
		{
			(*Assignment)->TryGetStringField(TEXT("host"), Host);
			(*Assignment)->TryGetNumberField(TEXT("port"), Port);
			(*Assignment)->TryGetStringField(TEXT("routingToken"), RoutingToken);
		}
	}

	if (Status != LastStatus)
	{
		UE_LOG(LogLyraMatchmaking, Log, TEXT("Ticket %s: %s"), *TicketId, *Status);
		LastStatus = Status;
	}

	// 빈 서버가 없으면 ALLOCATING에서 QUEUED로 돌아올 수 있다. 둘 다 계속 기다린다.
	if (Status == TEXT("TICKET_STATUS_QUEUED") || Status == TEXT("TICKET_STATUS_ALLOCATING"))
	{
		SchedulePoll();
		return;
	}

	if (Status == TEXT("TICKET_STATUS_MATCHED"))
	{
		StopMatchmaking(LOCTEXT("Connecting", "서버에 접속하는 중..."));
		ConnectToServer(FString::Printf(TEXT("%s:%d"), *Host, Port), RoutingToken);
	}
	else if (Status == TEXT("TICKET_STATUS_CANCELLED"))
	{
		// 취소 요청의 응답보다 조회가 먼저 취소를 알아챈 경우다.
		StopMatchmaking(LOCTEXT("Cancelled", "취소했습니다"));
	}
	else
	{
		UE_LOG(LogLyraMatchmaking, Warning, TEXT("Matchmaking ended without a match: %s %s"), *Status, *FailureReason);
		StopMatchmaking(LOCTEXT("NoMatch", "상대를 찾지 못했습니다"));
	}
}

void ULyraMatchmakingSubsystem::CancelMatchmaking()
{
	if (TicketId.IsEmpty())
	{
		UE_LOG(LogLyraMatchmaking, Warning, TEXT("%s"), bMatchmaking ? TEXT("Ticket is still being created, try again") : TEXT("Not matchmaking"));
		return;
	}

	UE_LOG(LogLyraMatchmaking, Log, TEXT("Cancelling ticket %s"), *TicketId);
	const TSharedRef<IHttpRequest> Request = MakeRequest(TEXT("DELETE"), TEXT("/v1/tickets/") + TicketId);
	Request->OnProcessRequestComplete().BindUObject(this, &ThisClass::HandleTicketCancelled, TicketId);
	Request->ProcessRequest();
}

void ULyraMatchmakingSubsystem::HandleTicketCancelled(FHttpRequestPtr Request, FHttpResponsePtr Response, bool bConnected, FString CancelledTicketId)
{
	if (CancelledTicketId != TicketId)
	{
		// 그사이 폴링이 먼저 결과를 받아 끝났다.
		return;
	}

	// 폴링은 취소 요청 중에도 계속 돈다. 취소되지 않으면 그대로 두어 매칭 결과를 따른다.
	const int32 Code = bConnected && Response.IsValid() ? Response->GetResponseCode() : 0;
	if (Code == EHttpResponseCodes::Ok || Code == EHttpResponseCodes::NotFound)
	{
		UE_LOG(LogLyraMatchmaking, Log, TEXT("Ticket %s cancelled"), *TicketId);
		StopMatchmaking(LOCTEXT("Cancelled", "취소했습니다"));
	}
	else if (Code == EHttpResponseCodes::BadRequest)
	{
		UE_LOG(LogLyraMatchmaking, Warning, TEXT("Too late to cancel ticket %s, a server is being allocated"), *TicketId);
	}
	else
	{
		UE_LOG(LogLyraMatchmaking, Warning, TEXT("Cancelling ticket %s failed (HTTP %d), still in the queue"), *TicketId, Code);
	}
}

void ULyraMatchmakingSubsystem::ConnectToServer(const FString& Address, const FString& RoutingToken)
{
	APlayerController* PlayerController = GetGameInstance()->GetFirstLocalPlayerController();
	if (!PlayerController)
	{
		UE_LOG(LogLyraMatchmaking, Error, TEXT("Matched with %s but there is no local player to connect"), *Address);
		return;
	}

	// Quilkin 플러그인은 접속용 소켓이 만들어질 때 토큰을 복사해 두고, 그 소켓으로 보내는 패킷 끝에 붙인다.
	// 그래서 ClientTravel보다 먼저 넘긴다.
	TArray<uint8> Token;
	FBase64::Decode(RoutingToken, Token);
	UQuilkinConfigSubsystem* Quilkin = UQuilkinConfigSubsystem::Get();
	Quilkin->SetRoutingToken(Token);
	Quilkin->PacketHandling = true;
	Quilkin->SetEnabled(!Token.IsEmpty());

	UE_LOG(LogLyraMatchmaking, Log, TEXT("Matched, connecting to %s (%s)"), *Address, Token.IsEmpty() ? TEXT("direct") : TEXT("through Quilkin"));
	PlayerController->ClientTravel(Address, TRAVEL_Absolute);
}

void ULyraMatchmakingSubsystem::StopMatchmaking(const FText& Message)
{
	GetGameInstance()->GetTimerManager().ClearTimer(PollTimer);
	bMatchmaking = false;
	TicketId.Empty();
	LastStatus.Empty();
	SetStatusMessage(Message);
}

void ULyraMatchmakingSubsystem::SetStatusMessage(const FText& Message)
{
	StatusMessage = Message;
	OnChanged.Broadcast();
}

#undef LOCTEXT_NAMESPACE
