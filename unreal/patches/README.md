# Lyra 패치

플러그인만으로 해결할 수 없어 Lyra 원본(코드, Config)을 고쳐야 할 때만 여기에 diff를 둔다.
현재 패치 없음.

## 규칙

- 파일 하나에 목적 하나. 이름은 `0001-짧은-설명.patch` 형식.
- 경로는 Lyra 프로젝트 루트 기준.
- 파일 맨 위에 왜 플러그인으로 해결할 수 없었는지 한 줄 적는다.
- 바이너리 에셋(`.uasset`)은 패치로 만들 수 없으므로, 에셋 수정이 필요하면 내 Game Feature 플러그인에서 대체하는 방법을 먼저 찾는다.

## 만드는 법

Lyra를 받은 직후 원본 상태를 로컬 git으로 커밋해 두면 diff를 만들기 쉽다. (이 로컬 저장소는 공개하지 않는다.)

```powershell
git -C "C:\경로\Lyra" diff -- Config/DefaultEngine.ini > unreal\patches\0001-quilkin-packet-handler.patch
```

## 적용하는 법

`git apply`는 Lyra 폴더가 git 저장소가 아니어도 동작한다.

```powershell
git -C "C:\경로\Lyra" apply "C:\경로\portfolio\unreal\patches\0001-quilkin-packet-handler.patch"
```

## 예상되는 패치

| 단계 | 내용 |
|---|---|
| E | `Config/DefaultEngine.ini`에 Quilkin 토큰 `HandlerComponent` 등록 |
| D | 서버 패키징 시 쿠킹할 맵 지정 (`Config/DefaultGame.ini`) |
