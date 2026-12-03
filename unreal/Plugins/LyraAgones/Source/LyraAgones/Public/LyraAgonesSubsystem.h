#pragma once

#include "Subsystems/GameInstanceSubsystem.h"

#include "LyraAgonesSubsystem.generated.h"

/**
 * 데디서버에서만 생성되는 Agones 연동 서브시스템.
 *
 * 구현 예정 (C단계):
 *  - 맵/Experience 로드 완료 시 Ready()
 *  - 매치 종료 또는 모든 플레이어 이탈 시 Shutdown()
 *  - Allocated 시 GameServer 어노테이션(matchmaker/players)을 읽어 허용 플레이어 목록 보관
 */
UCLASS()
class LYRAAGONES_API ULyraAgonesSubsystem : public UGameInstanceSubsystem
{
	GENERATED_BODY()

public:
	virtual bool ShouldCreateSubsystem(UObject* Outer) const override;
	virtual void Initialize(FSubsystemCollectionBase& Collection) override;
	virtual void Deinitialize() override;
};
