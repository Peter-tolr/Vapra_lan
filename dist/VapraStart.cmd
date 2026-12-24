@echo off
chcp 65001 >nul
setlocal
rem 一键启动：独立进程，关闭本 cmd 窗口不会终止服务；本脚本不添加防火墙规则。
if not exist "%~dp0vapralan.exe" (
  echo 找不到 vapralan.exe，请保持 VapraStart.cmd 与 vapralan.exe 在同一目录。
  pause
  exit /b 1
)
start "" "%~dp0vapralan.exe" start %*
if errorlevel 1 (
  echo 无法创建 Vapra 进程。请检查杀毒软件或路径权限后重试。
  pause
  exit /b 1
)
endlocal
