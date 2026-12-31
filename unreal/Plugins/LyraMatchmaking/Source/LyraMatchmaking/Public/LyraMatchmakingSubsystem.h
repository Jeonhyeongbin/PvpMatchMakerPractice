#pragma once

#include "Engine/TimerHandle.h"
#include "Interfaces/IHttpRequest.h"
#include "Subsystems/GameInstanceSubsystem.h"

#include "LyraMatchmakingSubsystem.generated.h"

/**
 * 클라이언트에서만 생성되는 매치메이킹 서브시스템.
 *
 * API 게이트웨이의 HTTP/JSON을 부른다. 순서와 규칙은 services/matchmaker/README.md의 "클라이언트 연동 흐름"을 따른다.
 *   POST /v1/tickets → 2초마다 GET /v1/tickets/{id} → MATCHED면 ClientTravel(host:port)
 *   취소: DELETE /v1/tickets/{id}
 */
UCLASS(Config = Game)
class LYRAMATCHMAKING_API ULyraMatchmakingSubsystem : public UGameInstanceSubsystem
{
	GENERATED_BODY()

public:
	virtual bool ShouldCreateSubsystem(UObject* Outer) const override;
	virtual void Initialize(FSubsystemCollectionBase& Collection) override;
	virtual void Deinitialize() override;

	/**
	 * 대기열에 참가하고 결과가 나올 때까지 폴링한다. 매칭되면 그 서버로 접속한다. 콘솔 명령: Matchmake <gameMode> <playerId>
	 * 플레이어가 입력한 아이디가 그대로 플레이어 ID다. 같은 아이디면 어느 PC에서 켜도 전적이 이어진다. 비밀번호는 없다.
	 */
	void StartMatchmaking(const FString& GameMode, const FString& InPlayerId);

	/** 대기를 취소한다. 이미 서버 할당이 시작됐으면 취소되지 않고 매칭 결과를 따른다. 콘솔 명령: CancelMatchmaking */
	void CancelMatchmaking();

	bool IsMatchmaking() const { return bMatchmaking; }

	/** 취소하려면 티켓 ID가 있어야 한다. 참가 요청의 응답을 받기 전에는 false다. */
	bool CanCancel() const { return !TicketId.IsEmpty(); }

	/** 마지막으로 매칭한 아이디. 게임을 하고 메뉴로 돌아왔을 때 입력칸을 다시 채운다. */
	const FString& GetPlayerId() const { return PlayerId; }

	/** 플레이어에게 보여 줄 안내 문구. */
	const FText& GetStatusMessage() const { return StatusMessage; }

	/** 매칭 상태나 안내 문구가 바뀌면 알린다. */
	FSimpleMulticastDelegate OnChanged;

private:
	TSharedRef<IHttpRequest> MakeRequest(const TCHAR* Verb, const FString& Path) const;

	void HandleTicketCreated(FHttpRequestPtr Request, FHttpResponsePtr Response, bool bConnected);

	void SchedulePoll();
	void PollTicket();
	void HandleTicketPolled(FHttpRequestPtr Request, FHttpResponsePtr Response, bool bConnected, FString PolledTicketId);

	void HandleTicketCancelled(FHttpRequestPtr Request, FHttpResponsePtr Response, bool bConnected, FString CancelledTicketId);

	void StopMatchmaking(const FText& Message);
	void SetStatusMessage(const FText& Message);

	/** RoutingToken은 base64다. 비어 있으면 Quilkin을 거치지 않고 게임 서버에 바로 접속한다. */
	void ConnectToServer(const FString& Address, const FString& RoutingToken);

	/** API 게이트웨이 주소. DefaultGame.ini에서 바꿀 수 있다. */
	UPROPERTY(Config)
	FString GatewayUrl = TEXT("http://127.0.0.1:8080");

	/** 참가 요청을 보낸 때부터 끝난 상태가 될 때까지 true. */
	bool bMatchmaking = false;

	FString PlayerId;

	FString TicketId;

	/** 마지막으로 받은 티켓 상태. 바뀔 때만 로그를 남기려고 둔다. */
	FString LastStatus;

	FText StatusMessage;

	FTimerHandle PollTimer;
};
