@echo off
setlocal
title yardr trial: collect
call "%~dp0bin\env.cmd" || goto failed
sh "%TRIAL%\bin\collect.sh" || goto failed
echo.
echo COLLECTED in "%TRIAL%\report.txt". Read it, then send that one file.
pause
exit /b 0

:failed
echo.
echo NOT COLLECTED. What went wrong is above.
pause
exit /b 1
