#pragma once

#include "Subsystems/GameInstanceSubsystem.h"

#include "LyraMatchmakingSubsystem.generated.h"

/**
 * 클라이언트에서만 생성되는 매치메이킹 서브시스템.
 *
 * 구현 예정:
 *  - (B단계) POST /v1/tickets → GET /v1/tickets/{id} 폴링 → Matched 시 ClientTravel(host:port)
 *  - (B단계) 콘솔 명령 "Matchmake <gameMode>" / "CancelMatchmaking"
 *  - (E단계) assignment.routingToken을 Quilkin 패킷 핸들러에 전달
 */
UCLASS()
class LYRAMATCHMAKING_API ULyraMatchmakingSubsystem : public UGameInstanceSubsystem
{
	GENERATED_BODY()

public:
	virtual bool ShouldCreateSubsystem(UObject* Outer) const override;
	virtual void Initialize(FSubsystemCollectionBase& Collection) override;
	virtual void Deinitialize() override;
};
