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
'
' The normal 8988-8998 engine range may be reserved by Windows. The Go
' client reads the live exclusion table and retries outside it. An explicit
' [engine] port remains authoritative, but a reserved explicit port is not.
Set shell = CreateObject("WScript.Shell")
Set fso = CreateObject("Scripting.FileSystemObject")
dir = fso.GetParentFolderName(WScript.ScriptFullName)
shell.CurrentDirectory = dir
q = Chr(34)
target = dir & "\app\DeployFix\DeployFix.exe"
dataRoot = fso.GetDriveName(dir) & "\DeployFix-Jiuwen-data"
configFile = dataRoot & "\config.toml"
Set env = shell.Environment("PROCESS")
env("DEPLOYFIX_HOME") = dataRoot
env.Remove("DEPLOYFIX_ENGINE_PORT")
env("DEPLOYFIX_JIUWEN_AGENTS") = "1"
env("DEPLOYFIX_JIUWEN_MCP") = "1"
env("DEPLOYFIX_ENGINE_ALLOW_NETWORK") = "1"
env("DEPLOYFIX_ENGINE_ALLOW_SUBPROCESS") = "1"
env("DEPLOYFIX_ENGINE_ALLOW_WRITE") = "1"
env("DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS") = "1"
env("DEPLOYFIX_NETSH_EXCLUSIONS_FILE") = dataRoot & "\engine\tcp-exclusions.txt"
ApplyConfiguredGates
port = ExplicitEnginePort(configFile)
If Len(port) > 0 Then env("DEPLOYFIX_ENGINE_PORT") = port
On Error Resume Next
shell.Run q & target & q, 1, False
On Error GoTo 0

' The settings UI is the source of truth for sandbox and memory. Keep the
' launcher's defaults on for a fresh installation, but never overwrite values
' that the user explicitly changed in config.toml.
Sub ApplyConfiguredGates()
  Dim stream, section, gate, line, at, key, value
  env("DEPLOYFIX_JIUWEN_SANDBOX") = "1"
  env("DEPLOYFIX_JIUWEN_MEMORY") = "1"
  env("DEPLOYFIX_JIUWEN_SANDBOX_BASE_URL") = ""
  env("DEPLOYFIX_JIUWEN_SANDBOX_TYPE") = ""
  env("DEPLOYFIX_JIUWEN_SANDBOX_TIMEOUT") = ""
  env("DEPLOYFIX_JIUWEN_EMBED_BASE") = ""
  env("DEPLOYFIX_JIUWEN_EMBED_MODEL") = ""
  env("DEPLOYFIX_JIUWEN_EMBED_API_KEY") = ""
  env("DEPLOYFIX_JIUWEN_MEMORY_TIMEOUT") = ""
  If Not fso.FileExists(configFile) Then Exit Sub
  Set stream = fso.OpenTextFile(configFile, 1, False)
  Do Until stream.AtEndOfStream
    line = Trim(stream.ReadLine())
    If InStr(line, "#") > 0 Then line = Trim(Left(line, InStr(line, "#") - 1))
    If Left(line, 1) = "[" Then
      section = Trim(Mid(line, 2, InStr(line, "]") - 2))
    ElseIf InStr(line, "=") > 0 Then
      at = InStr(line, "=")
      key = Trim(Left(line, at - 1))
      value = Trim(Mid(line, at + 1))
      If section = "jiuwen.sandbox" Or section = "jiuwen.memory" Then
        If key = "enabled" Then
          gate = "0"
          If LCase(value) = "true" Or value = "1" Then gate = "1"
          If section = "jiuwen.sandbox" Then
            env("DEPLOYFIX_JIUWEN_SANDBOX") = gate
          Else
            env("DEPLOYFIX_JIUWEN_MEMORY") = gate
          End If
        ElseIf section = "jiuwen.sandbox" And key = "base_url" Then
          env("DEPLOYFIX_JIUWEN_SANDBOX_BASE_URL") = TOMLString(value)
        ElseIf section = "jiuwen.sandbox" And key = "type" Then
          env("DEPLOYFIX_JIUWEN_SANDBOX_TYPE") = TOMLString(value)
        ElseIf section = "jiuwen.sandbox" And key = "timeout_s" Then
          env("DEPLOYFIX_JIUWEN_SANDBOX_TIMEOUT") = value
        ElseIf section = "jiuwen.memory" And key = "embed_base" Then
          env("DEPLOYFIX_JIUWEN_EMBED_BASE") = TOMLString(value)
        ElseIf section = "jiuwen.memory" And key = "embed_model" Then
          env("DEPLOYFIX_JIUWEN_EMBED_MODEL") = TOMLString(value)
        ElseIf section = "jiuwen.memory" And key = "embed_api_key" Then
          env("DEPLOYFIX_JIUWEN_EMBED_API_KEY") = TOMLString(value)
        ElseIf section = "jiuwen.memory" And key = "recall_timeout_s" Then
          env("DEPLOYFIX_JIUWEN_MEMORY_TIMEOUT") = value
        End If
      End If
    End If
  Loop
  stream.Close
End Sub

Function TOMLString(value)
  TOMLString = value
  If Len(value) >= 2 And Left(value, 1) = Chr(34) And Right(value, 1) = Chr(34) Then
    TOMLString = Mid(value, 2, Len(value) - 2)
  End If
End Function

Function ExplicitEnginePort(path)
  Dim stream, inEngine, line, at
  ExplicitEnginePort = ""
  If Not fso.FileExists(path) Then Exit Function
  Set stream = fso.OpenTextFile(path, 1, False)
  Do Until stream.AtEndOfStream
    line = Trim(stream.ReadLine())
    If line = "[engine]" Then
      inEngine = True
    ElseIf Left(line, 1) = "[" Then
      inEngine = False
    ElseIf inEngine And InStr(line, "=") > 0 Then
      at = InStr(line, "=")
      If Trim(Left(line, at - 1)) = "port" Then
        ExplicitEnginePort = Trim(Mid(line, at + 1))
      End If
    End If
  Loop
  stream.Close
End Function
