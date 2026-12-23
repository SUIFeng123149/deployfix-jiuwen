@echo off
rem DeployFix command-line entry -- competition (openJiuwen DEMO) variant.
rem Same rule as DeployFix-Jiuwen.vbs: the data root is pinned to
rem %LOCALAPPDATA%\DeployFix-Jiuwen-data and never falls back to the normal build's
rem %USERPROFILE%\.deployfix.
rem NOTE: keep this file ASCII-only. cmd.exe reads .cmd byte-by-byte in the OEM code
rem page, so UTF-8 Chinese comments can be mangled into something it tries to run.
setlocal
set "DEPLOYFIX_HOME=%LOCALAPPDATA%\DeployFix-Jiuwen-data"
"%~dp0app\DeployFix\DeployFix.exe" %*
exit /b %ERRORLEVEL%
