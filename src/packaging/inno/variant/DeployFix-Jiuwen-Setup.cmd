@echo off
rem Competition (openJiuwen DEMO) variant bootstrap, extracted to {tmp} by
rem deployfix-jiuwen.iss and run instead of the inner DeployFix-Setup.exe directly.
rem
rem Why a wrapper: cmd.exe cannot reliably be handed a "set VAR=... && exe" prefix
rem through the quoting of one /c string (the value loses its backslashes -- verified),
rem and DEPLOYFIX_HOME must be set for the inner installer's process only.
rem
rem Effect: install.json records data_dir = %LOCALAPPDATA%\DeployFix-Jiuwen-data, so
rem `uninstall --purge` cleans the competition data and never the normal build's
rem %USERPROFILE%\.deployfix.
rem NOTE: keep this file ASCII-only (see DeployFix-Jiuwen.cmd).
setlocal
set "DEPLOYFIX_HOME=%LOCALAPPDATA%\DeployFix-Jiuwen-data"
"%~dp0DeployFix-Setup.exe" %*
exit /b %ERRORLEVEL%
