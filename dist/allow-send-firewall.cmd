@echo off
chcp 65001 >nul
setlocal
set "EXE=%~dp0vapralan.exe"
if not exist "%EXE%" (
  echo 找不到 vapralan.exe。
  pause
  exit /b 1
)
set "PORT=%~1"
if "%PORT%"=="" set "PORT=18081"
"%EXE%" firewall -scope send -send-port "%PORT%"
set "RC=%ERRORLEVEL%"
if not "%RC%"=="0" (
  echo.
  echo 添加失败，请右键本文件选择以管理员身份运行；规则本体不会被破坏。
  pause
  exit /b %RC%
)
if not "%VAPRA_NO_PAUSE%"=="1" pause
exit /b 0
