#include "LyraAgonesSubsystem.h"

#include "LyraAgonesLog.h"

#include UE_INLINE_GENERATED_CPP_BY_NAME(LyraAgonesSubsystem)

bool ULyraAgonesSubsystem::ShouldCreateSubsystem(UObject* Outer) const
{
	// 에디터의 -server 실행과 패키징된 LyraServer 모두에서 true.
	return IsRunningDedicatedServer() && Super::ShouldCreateSubsystem(Outer);
}

void ULyraAgonesSubsystem::Initialize(FSubsystemCollectionBase& Collection)
{
	Super::Initialize(Collection);
	UE_LOG(LogLyraAgones, Log, TEXT("LyraAgones subsystem initialized (Agones integration not implemented yet)"));
}

void ULyraAgonesSubsystem::Deinitialize()
{
	UE_LOG(LogLyraAgones, Log, TEXT("LyraAgones subsystem deinitialized"));
	Super::Deinitialize();
}
