@echo off
rem Competition (openJiuwen DEMO) variant bootstrap, extracted to {tmp} by
rem deployfix-jiuwen.iss and run instead of the inner DeployFix-Setup.exe directly.
rem
rem Why a wrapper: cmd.exe cannot reliably be handed a "set VAR=... && exe" prefix
rem through the quoting of one /c string (the value loses its backslashes -- verified),
rem and DEPLOYFIX_HOME must be set for the inner installer's process only.
rem
rem Effect: install.json records data_dir on the selected install drive, so
rem `uninstall --purge` cleans the competition data and never the normal build's
rem %USERPROFILE%\.deployfix.
rem The outer installer extracts only DeployFix-Setup.exe beside this file; it
rem does not extract the installed launcher. Keep the setup environment here so
rem the silent install never forwards a launcher-only option to Setup.exe.
rem NOTE: keep this file ASCII-only.
setlocal
rem Always use D:, including while running from a system-temp extraction.
rem Do not derive the data root from this temporary path or a UNC source share.
set "DEPLOYFIX_HOME=D:\DeployFix-Jiuwen-data"
set "DEPLOYFIX_JIUWEN_AGENTS=1"
set "DEPLOYFIX_JIUWEN_MCP=1"
set "DEPLOYFIX_JIUWEN_SANDBOX=1"
set "DEPLOYFIX_JIUWEN_MEMORY=1"
set "DEPLOYFIX_ENGINE_ALLOW_NETWORK=1"
set "DEPLOYFIX_ENGINE_ALLOW_SUBPROCESS=1"
set "DEPLOYFIX_ENGINE_ALLOW_WRITE=1"
set "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1"
"%~dp0DeployFix-Setup.exe" %*
exit /b %ERRORLEVEL%
