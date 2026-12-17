@echo off
setlocal
title NetEnv
cd /d "%~dp0"
if not defined NETENV_HOME for /f "tokens=2,*" %%A in ('reg.exe query HKCU\Environment /v NETENV_HOME 2^>nul') do if /i "%%A"=="REG_SZ" set "NETENV_HOME=%%B"
if not exist "bin\netenv.exe" (
  echo NetEnv is missing. Build the project with scripts\build.ps1 first.
  pause
  exit /b 1
)
"bin\netenv.exe" web
if errorlevel 1 pause
endlocal
