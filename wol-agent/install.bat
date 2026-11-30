@echo off
setlocal
set "AGENT_DIR=%~dp0"
set "AGENT_EXE=%AGENT_DIR%wol-agent.exe"

if not exist "%AGENT_EXE%" (
    echo [ERROR] wol-agent.exe not found. Please build it first:
    echo   go build -ldflags="-s -w" -o wol-agent.exe
    pause
    exit /b 1
)

where nssm >nul 2>&1
if %errorlevel% neq 0 (
    echo [ERROR] nssm not found in PATH.
    echo Download nssm from: https://nssm.cc/download
    echo Place nssm.exe in a PATH directory or in this folder.
    pause
    exit /b 1
)

echo Installing wol-agent as Windows Service...
nssm stop WolAgent >nul 2>&1
nssm remove WolAgent confirm >nul 2>&1
REM Configuration lives in "%AGENT_DIR%config.toml"
REM   port          - HTTP listen port (default 32249)
REM   token - Bearer token required by every agent API endpoint except /api/v1/status
REM   Create/edit config.toml before starting the service, e.g.:
REM     echo port = "32249" > "%AGENT_DIR%config.toml"
REM     echo token = "your-secret-token" >> "%AGENT_DIR%config.toml"
nssm install WolAgent "%AGENT_EXE%" --port 32249
nssm set WolAgent AppDirectory "%AGENT_DIR%"
nssm set WolAgent Start SERVICE_AUTO_START
nssm set WolAgent Description "Wake-on-LAN Agent - remote status check and shutdown"
nssm start WolAgent
echo.
echo Service installed and started successfully.
pause
