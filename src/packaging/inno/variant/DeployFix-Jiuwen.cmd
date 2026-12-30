@echo off
rem DeployFix command-line entry -- competition (openJiuwen DEMO) variant.
rem Every graphical or command-line entry delegates to the same launcher, so
rem the data root, openJiuwen gates, and engine setup cannot drift by entry point.
setlocal
set "DEPLOYFIX_HOME=D:\DeployFix-Jiuwen-data"
set "DEPLOYFIX_JIUWEN_AGENTS=1"
set "DEPLOYFIX_JIUWEN_MCP=1"
set "DEPLOYFIX_JIUWEN_SANDBOX=1"
set "DEPLOYFIX_JIUWEN_MEMORY=1"
set "DEPLOYFIX_ENGINE_ALLOW_NETWORK=1"
set "DEPLOYFIX_ENGINE_ALLOW_SUBPROCESS=1"
set "DEPLOYFIX_ENGINE_ALLOW_WRITE=1"
set "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1"
if exist "%~dp0app\DeployFix\DeployFix.exe" goto installed
rem Keep the inner installer's unpack directory on the selected install drive.
set "DEPLOYFIX_JIUWEN_SETUP_STAGE=D:\DeployFix-Jiuwen-setup"
if not exist "%DEPLOYFIX_JIUWEN_SETUP_STAGE%\" mkdir "%DEPLOYFIX_JIUWEN_SETUP_STAGE%" || exit /b 1
set "TEMP=%DEPLOYFIX_JIUWEN_SETUP_STAGE%"
set "TMP=%DEPLOYFIX_JIUWEN_SETUP_STAGE%"
"%~dp0DeployFix-Setup.exe" %*
set "JIUWEN_SETUP_EXIT=%ERRORLEVEL%"
rd /s /q "%DEPLOYFIX_JIUWEN_SETUP_STAGE%" 2>nul
exit /b %JIUWEN_SETUP_EXIT%

:installed
"%~dp0app\DeployFix\DeployFix.exe" %*
exit /b %ERRORLEVEL%
