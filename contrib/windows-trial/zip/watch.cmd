@echo off
setlocal
title yardr trial: the sessions
call "%~dp0bin\env.cmd" || goto failed
if not exist "%TRIAL%\data\ready" (
  echo Nothing to watch yet: run start.cmd first.
  goto failed
)
herdr session attach yardr-trial
if not errorlevel 1 exit /b 0
:failed
pause
exit /b 1
