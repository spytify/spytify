@echo off
rem Spytify's uninstaller for Windows, shipped in the zip beside Spytify.exe.
rem It removes what Spytify keeps for your Windows account: its settings, the
rem window's preferences, its logs, crash logs and covers. It asks first. Your
rem recordings stay where they are, and so does Spytify's folder, which you
rem delete yourself once this is done. UNINSTALL.md says more.
setlocal
if not defined APPDATA goto noenv
if not defined LOCALAPPDATA goto noenv

echo Spytify's uninstaller removes its settings, logs and caches:
echo.
echo   "%APPDATA%\spytify"
echo   "%APPDATA%\fyne\org.spytify.ui"
echo   "%LOCALAPPDATA%\Spytify"
echo   "%LOCALAPPDATA%\fyne\org.spytify.ui"
echo.
echo Your recordings stay where they are. Quit Spytify before you go on.
echo.
set "answer="
set /p "answer=Remove them? [y/N] "
if /i not "%answer%"=="y" goto keep

rem A folder that stays holds a file Spytify still has open.
set "left="
for %%d in ("%APPDATA%\spytify" "%APPDATA%\fyne\org.spytify.ui" "%LOCALAPPDATA%\Spytify" "%LOCALAPPDATA%\fyne\org.spytify.ui") do (
  if exist "%%~d\" rd /s /q "%%~d" 2>nul
  if exist "%%~d\" (
    set "left=1"
    echo Could not remove "%%~d"
  )
)
if defined left goto running
echo.
echo Done. To finish, delete Spytify's folder:
echo   "%~dp0"
goto end

:running
echo.
echo Spytify may still be running: quit it, then run this again.
goto end

:keep
echo Nothing was removed.
goto end

:noenv
echo APPDATA or LOCALAPPDATA is not set: nothing was removed.

:end
echo.
pause
endlocal
