# syntax=docker/dockerfile:1
FROM mcr.microsoft.com/dotnet/sdk:10.0 AS build
WORKDIR /src

# 패키지 복원을 별도 레이어로 캐시한다.
COPY src/Matchmaker.Api/Matchmaker.Api.csproj src/Matchmaker.Api/
RUN dotnet restore src/Matchmaker.Api/Matchmaker.Api.csproj

COPY src/ src/
RUN dotnet publish src/Matchmaker.Api/Matchmaker.Api.csproj -c Release -o /app --no-restore

FROM mcr.microsoft.com/dotnet/aspnet:10.0 AS runtime
WORKDIR /app
COPY --from=build /app .

# aspnet 이미지에 포함된 non-root 사용자로 실행한다.
USER $APP_UID
EXPOSE 8080
ENTRYPOINT ["dotnet", "Matchmaker.Api.dll"]
