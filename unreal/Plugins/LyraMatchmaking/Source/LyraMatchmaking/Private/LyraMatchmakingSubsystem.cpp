#include "LyraMatchmakingSubsystem.h"

#include "LyraMatchmakingLog.h"

#include UE_INLINE_GENERATED_CPP_BY_NAME(LyraMatchmakingSubsystem)

bool ULyraMatchmakingSubsystem::ShouldCreateSubsystem(UObject* Outer) const
{
	// 에디터 바이너리로 -server 실행하면 ClientOnly 모듈도 로드되므로 여기서 한 번 더 거른다.
	return !IsRunningDedicatedServer() && Super::ShouldCreateSubsystem(Outer);
}

void ULyraMatchmakingSubsystem::Initialize(FSubsystemCollectionBase& Collection)
{
	Super::Initialize(Collection);
	UE_LOG(LogLyraMatchmaking, Log, TEXT("LyraMatchmaking subsystem initialized (matchmaking not implemented yet)"));
}

void ULyraMatchmakingSubsystem::Deinitialize()
{
	UE_LOG(LogLyraMatchmaking, Log, TEXT("LyraMatchmaking subsystem deinitialized"));
	Super::Deinitialize();
}
