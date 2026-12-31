#include "LyraMatchmakingWidget.h"

#include "Components/Button.h"
#include "Components/EditableTextBox.h"
#include "Components/TextBlock.h"
#include "Engine/GameInstance.h"
#include "Engine/World.h"
#include "GameFramework/PlayerController.h"
#include "GameMapsSettings.h"
#include "LyraMatchmakingLog.h"
#include "LyraMatchmakingSubsystem.h"
#include "Misc/PackageName.h"
#include "QuilkinSettings.h"

#include UE_INLINE_GENERATED_CPP_BY_NAME(LyraMatchmakingWidget)

namespace
{
	// 경로로만 참조하므로, 클라이언트를 패키징할 때는 이 플러그인의 콘텐츠를 항상 쿠킹하도록 설정해야 한다.
	const TCHAR* WidgetClassPath = TEXT("/LyraMatchmaking/W_Matchmaking.W_Matchmaking_C");

	/** Lyra의 메뉴 레이아웃(CommonGame이 1000에 올림)보다 아래에 둔다. 설정 같은 다른 화면이 열리면 그 뒤로 가려진다. */
	constexpr int32 WidgetZOrder = 0;
}

void ULyraMatchmakingWidget::NativeOnInitialized()
{
	Super::NativeOnInitialized();
	StartButton->OnClicked.AddDynamic(this, &ThisClass::HandleStartClicked);
	CancelButton->OnClicked.AddDynamic(this, &ThisClass::HandleCancelClicked);
}

void ULyraMatchmakingWidget::NativeConstruct()
{
	Super::NativeConstruct();
	ULyraMatchmakingSubsystem* Matchmaking = GetMatchmaking();
	if (!Matchmaking)
	{
		return;
	}
	Matchmaking->OnChanged.AddUObject(this, &ThisClass::Refresh);
	PlayerIdInput->SetText(FText::FromString(Matchmaking->GetPlayerId()));
	Refresh();
	if (!Matchmaking->IsMatchmaking())
	{
		// 게임을 하고 메뉴로 돌아왔을 때 지난 매칭의 안내("접속하는 중")가 남지 않게 한다.
		StatusText->SetText(FText::GetEmpty());
	}
}

void ULyraMatchmakingWidget::NativeDestruct()
{
	if (ULyraMatchmakingSubsystem* Matchmaking = GetMatchmaking())
	{
		Matchmaking->OnChanged.RemoveAll(this);
	}
	Super::NativeDestruct();
}

void ULyraMatchmakingWidget::HandleStartClicked()
{
	GetMatchmaking()->StartMatchmaking(GameMode, PlayerIdInput->GetText().ToString());
}

void ULyraMatchmakingWidget::HandleCancelClicked()
{
	GetMatchmaking()->CancelMatchmaking();
}

void ULyraMatchmakingWidget::Refresh()
{
	const ULyraMatchmakingSubsystem* Matchmaking = GetMatchmaking();
	PlayerIdInput->SetIsEnabled(!Matchmaking->IsMatchmaking());
	StartButton->SetIsEnabled(!Matchmaking->IsMatchmaking());
	CancelButton->SetIsEnabled(Matchmaking->CanCancel());
	StatusText->SetText(Matchmaking->GetStatusMessage());
}

ULyraMatchmakingSubsystem* ULyraMatchmakingWidget::GetMatchmaking() const
{
	return UGameInstance::GetSubsystem<ULyraMatchmakingSubsystem>(GetGameInstance());
}

void ULyraMatchmakingMenuSubsystem::OnWorldBeginPlay(UWorld& InWorld)
{
	Super::OnWorldBeginPlay(InWorld);

	const FString MapName = UWorld::RemovePIEPrefix(InWorld.GetOutermost()->GetName());
	const FString MenuMapName = FPackageName::ObjectPathToPackageName(UGameMapsSettings::GetGameDefaultMap());
	APlayerController* Player = InWorld.GetFirstPlayerController();
	if (!Player || InWorld.GetNetMode() != NM_Standalone || MapName != MenuMapName)
	{
		return;
	}

	// 매치가 끝나고 메뉴로 돌아왔다. 토큰을 계속 붙이면 메뉴의 방 만들기, 방 찾기로 접속할 때 서버가 패킷을 읽지 못한다.
	UQuilkinConfigSubsystem::Get()->SetEnabled(false);

	UClass* WidgetClass = LoadClass<ULyraMatchmakingWidget>(nullptr, WidgetClassPath);
	if (!WidgetClass)
	{
		UE_LOG(LogLyraMatchmaking, Error, TEXT("Could not load the matchmaking widget %s"), WidgetClassPath);
		return;
	}
	// AddToViewport는 Lyra 레이아웃이 있는 플레이어 층보다 항상 위에 그려지므로 쓰지 않는다.
	CreateWidget<ULyraMatchmakingWidget>(Player, WidgetClass)->AddToPlayerScreen(WidgetZOrder);
}
