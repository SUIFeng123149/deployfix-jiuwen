' DeployFix launcher -- competition (openJiuwen DEMO) variant.
'
' Why this variant ships its own launcher (the normal build does not):
'   1. The inner installer (DeployFix-Setup.exe) writes a DeployFix.vbs that sets NO
'      environment at all, so a double-click runs the app with DEPLOYFIX_HOME unset and
'      the app falls back to %USERPROFILE%\.deployfix -- i.e. it would share the normal
'      build's data (sessions, knowledge base, deployed projects).
'   2. DEPLOYFIX_HOME is the only external override for the data root
'      (src/internal/install/client.go:102 ClientDataRoot).
'   3. The data root must live OUTSIDE the install root: every overwrite-install makes
'      the inner installer wipe the whole root (src/internal/install/client.go:511), so
'      data kept inside it would be deleted on each upgrade.
'
' Why a separate file instead of overwriting the inner DeployFix.vbs: install.json
' records a sha256 per file, so rewriting the inner launcher would make `status` report
' it as user-modified (changed_count != 0).
'
' Style note: keep this file ASCII-only. WSH reads .vbs in the OEM/ANSI code page
' unless it carries a UTF-16 BOM, so UTF-8 comments arrive as mojibake.
Set shell = CreateObject("WScript.Shell")
Set fso = CreateObject("Scripting.FileSystemObject")
dir = fso.GetParentFolderName(WScript.ScriptFullName)
shell.CurrentDirectory = dir
q = Chr(34)
target = dir & "\app\DeployFix\DeployFix.exe"
dataRoot = shell.ExpandEnvironmentStrings("%LOCALAPPDATA%") & "\DeployFix-Jiuwen-data"
Set env = shell.Environment("PROCESS")
env("DEPLOYFIX_HOME") = dataRoot
env("DEPLOYFIX_JIUWEN_AGENTS") = "1"
env("DEPLOYFIX_JIUWEN_MCP") = "1"
env("DEPLOYFIX_JIUWEN_SANDBOX") = "1"
env("DEPLOYFIX_JIUWEN_MEMORY") = "1"
shell.Run q & target & q, 1, False
