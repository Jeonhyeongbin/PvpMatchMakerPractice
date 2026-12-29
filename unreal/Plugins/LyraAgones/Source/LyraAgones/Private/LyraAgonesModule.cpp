#include "AgonesSubsystem.h"
#include "LyraAgonesLog.h"
#include "Modules/ModuleManager.h"

DEFINE_LOG_CATEGORY(LogLyraAgones);

class FLyraAgonesModule : public IModuleInterface
{
public:
	virtual void StartupModule() override
	{
		// Agones 플러그인은 서버가 켜지면 스스로 Ready를 보낸다. 맵을 불러오는 중에 할당되지 않도록 끄고,
		// Experience 로드가 끝났을 때 ULyraAgonesSubsystem이 부른다.
		GetMutableDefault<UAgonesSubsystem>()->bDisableAutoConnect = true;
	}
};

IMPLEMENT_MODULE(FLyraAgonesModule, LyraAgones);
