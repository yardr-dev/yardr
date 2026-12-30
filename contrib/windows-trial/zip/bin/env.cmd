@echo off
rem What every .cmd of the trial calls first: where things are, for this window
rem alone. TRIAL is the folder the zip was unpacked to.
for %%I in ("%~dp0..") do set "TRIAL=%%~fI"

rem A default Git for Windows puts git on PATH and not the sh beside it.
set "GITBIN="
for /f "delims=" %%G in ('where git 2^>nul') do call :beside "%%~dpG.."
call :beside "%ProgramFiles%\Git"
call :beside "%LOCALAPPDATA%\Programs\Git"
if not defined GITBIN (
  echo Git for Windows was not found. Install it from https://git-scm.com/download/win
  echo with its default choices, then try again.
  exit /b 1
)
set "PATH=%TRIAL%\bin;%GITBIN%;%PATH%;%USERPROFILE%\.local\bin"
if not defined CLAUDE_CODE_GIT_BASH_PATH set "CLAUDE_CODE_GIT_BASH_PATH=%GITBIN%\bash.exe"

rem The yard, herdr's sessions and herdr's settings stay in the folder.
set "YARDR_HOME=%TRIAL%\data\yard"
set "YARDR_ACTOR=tester"
set "XDG_CONFIG_HOME=%TRIAL%\data\config"
set "XDG_STATE_HOME=%TRIAL%\data\state"
set "HERDR_SOCKET_PATH="
set "HERDR_SESSION="
exit /b 0

:beside
if defined GITBIN exit /b 0
if exist "%~f1\bin\sh.exe" set "GITBIN=%~f1\bin"
exit /b 0
