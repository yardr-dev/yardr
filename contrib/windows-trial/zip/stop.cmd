@echo off
setlocal
title yardr trial: stop
call "%~dp0bin\env.cmd" || goto failed
if not exist "%YARDR_HOME%" (
  echo Nothing was started from this folder.
  pause
  exit /b 0
)
set "BAD="
yardr down --yes --handoff-wait 0 || set "BAD=1"
rem yardr leaves herdr running, for other yards. This session is the trial's own.
herdr --session yardr-trial server stop
if defined BAD goto failed
echo.
echo STOPPED. start.cmd goes on where you left off, or delete the whole folder.
pause
exit /b 0

:failed
echo.
echo NOT STOPPED, or not all of it. What went wrong is above.
pause
exit /b 1
