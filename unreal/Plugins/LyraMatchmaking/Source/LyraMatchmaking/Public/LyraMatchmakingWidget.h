#pragma once

#include "Blueprint/UserWidget.h"
#include "Subsystems/WorldSubsystem.h"

#include "LyraMatchmakingWidget.generated.h"

class UButton;
class UEditableTextBox;
class ULyraMatchmakingSubsystem;
class UTextBlock;

/**
 * 메인 메뉴의 아이디 입력칸과 매칭 버튼. 모양은 위젯 블루프린트 W_Matchmaking이 정하고, 여기서는 서브시스템에 연결한다.
 */
UCLASS(Abstract)
class LYRAMATCHMAKING_API ULyraMatchmakingWidget : public UUserWidget
{
	GENERATED_BODY()

protected:
	virtual void NativeOnInitialized() override;
	virtual void NativeConstruct() override;
	virtual void NativeDestruct() override;

	/** "매칭 시작"을 누르면 참가할 게임 모드. */
	UPROPERTY(EditAnywhere, Category = "Matchmaking")
	FString GameMode = TEXT("elimination");

	UPROPERTY(meta = (BindWidget))
	TObjectPtr<UEditableTextBox> PlayerIdInput;

	UPROPERTY(meta = (BindWidget))
	TObjectPtr<UButton> StartButton;

	UPROPERTY(meta = (BindWidget))
	TObjectPtr<UButton> CancelButton;

	UPROPERTY(meta = (BindWidget))
	TObjectPtr<UTextBlock> StatusText;

private:
	UFUNCTION()
	void HandleStartClicked();

	UFUNCTION()
	void HandleCancelClicked();

	void Refresh();

	ULyraMatchmakingSubsystem* GetMatchmaking() const;
};

/** 메인 메뉴(게임의 기본 맵)가 시작되면 매칭 위젯을 띄운다. 맵을 떠나면 엔진이 위젯을 치운다. */
UCLASS()
class ULyraMatchmakingMenuSubsystem : public UWorldSubsystem
{
	GENERATED_BODY()

public:
	virtual void OnWorldBeginPlay(UWorld& InWorld) override;
};
