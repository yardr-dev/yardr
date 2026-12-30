@echo off
setlocal
title yardr trial: start
call "%~dp0bin\env.cmd" || goto failed
where claude >nul 2>nul
if errorlevel 1 (
  echo Claude Code was not found. Install it and sign in once: step 1 of CHECKLIST.html
  goto failed
)
if exist "%TRIAL%\data\ready" goto up
if exist "%TRIAL%\data" (
  echo The first start did not finish, and its half-made yard is in the way.
  echo Run collect.cmd if you want to send what happened. Then run stop.cmd,
  echo delete the folder "%TRIAL%\data" and run start.cmd again.
  goto failed
)
echo Making the sample repository and the yard. This takes about a minute.
sh "%TRIAL%\bin\setup.sh" || goto failed
:up
yardr up
if errorlevel 1 goto failed
set /p BEAD=<"%TRIAL%\data\ready"
rem The address is http://.../?token=...: the bead's page takes the same token.
for /f "tokens=1,2 delims=?" %%U in ('yardr web open --print') do start "" "%%Ubeads/%BEAD%?%%V"
echo.
echo STARTED. The yard's page opens in your browser. You may close this window.
pause
exit /b 0

:failed
echo.
echo NOT STARTED. What went wrong is above.
pause
exit /b 1
