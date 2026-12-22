<#
.SYNOPSIS
  Windows 原生「本地/脚本形态」验收（P3 达成标志的那条链，**不依赖 LLM、不依赖 WSL**）。

.DESCRIPTION
  P3 的达成标志是"一台没有 WSL 的 Windows 上跑通 local 与脚本形态"。完整 `up` 需要 LLM
  （agent 循环），所以本脚本验收的是**不依赖 LLM 的那半条链路**，它同样是"部署成功"的核心证据：

    ① 环境自检（selfcheck）            —— 本机是不是 Windows 原生、有没有把环境判错
    ② 生成并执行检查清单（check）       —— 只读探针：端口 / HTTP / 服务
    ③ 按**平台正确的方式**启动项目脚本  —— `deploy.ps1` / `start.cmd`（v0.28.0 的 shellenv 分流）
    ④ 再跑一次 check：探针从 CLOSED 变 OPEN —— "服务在跑且能被验证" 的客观证据
    ⑤ 收尾：停掉服务、确认端口回落、清理临时工程

  并且全程**断言没有用到 WSL**：每条执行过的命令都记进报告，最后 grep 一遍 `wsl`。

.PARAMETER Exe
  用哪个客户端跑（默认：已安装的 `%LOCALAPPDATA%\DeployFix\...\DeployFix.exe`，即用户实际双击的那个）。
  也可以给 `-Exe "python -m deployfix"` 用源码环境跑。

.EXAMPLE
  pwsh -File scripts/accept-local-windows.ps1
  pwsh -File scripts/accept-local-windows.ps1 -Exe "D:\.new_project\.win-venv\Scripts\python.exe -m deployfix"
#>
[CmdletBinding()]
param(
  [string]$Exe = "",
  [int]$Port = 18080,
  [switch]$Keep
)

# 注意（这次自己踩的两个 PowerShell 坑）：
#  ① `$ErrorActionPreference='Stop'` + `2>&1` 在 PowerShell 5.1 下会把**原生命令的 stderr**
#     变成终止错误 → 命令只是打印帮助/告警也会中断脚本。这里用 Continue，失败一律看退出码；
#  ② `$arr[1..($arr.Count-1)]` 当数组只有 1 个元素时是 `1..0` → 会**多传 `1 0` 两个参数**
#     （本脚本第一版就这么崩的：DeployFix.exe 收到 `1 0 version`）。基线参数要判空再加。
$ErrorActionPreference = "Continue"
$script:Failures = @()
$script:Commands = @()
$script:Log = New-Object System.Collections.Generic.List[string]

function Get-BaseArgs {
  # 用 `,` 逗号构造嵌套数组再展平：PowerShell 从函数返回**单元素数组**时会解包成字符串，
  # 那样调用方 `$base[0]` 会取到首字符 'C'（本脚本第一版就这么崩的）。
  $parts = @($script:ExeParts)
  return , $parts
}

function Say([string]$Text = "") {
  $script:Log.Add($Text)
  Write-Host $Text
}

function Check([string]$Label, $Got, $Expected) {
  $ok = ($Got -eq $Expected)
  Say ("  {0} {1}：{2}（期望 {3}）" -f $(if ($ok) { "OK" } else { "!!" }), $Label, $Got, $Expected)
  if (-not $ok) { $script:Failures += $Label }
  return $ok
}

function Invoke-DF {
  param([string[]]$Args, [switch]$AllowFail)
  $script:Commands += ($Args -join " ")
  $base = @(Get-BaseArgs)
  $rest = if ($base.Count -gt 1) { @($base[1..($base.Count - 1)]) } else { @() }
  $out = & $base[0] @rest @Args 2>&1
  $code = $LASTEXITCODE
  if (-not $AllowFail -and $code -ne 0) {
    Say "  !! 命令失败（退出码 $code）：$($Args -join ' ')"
    Say ($out | Select-Object -Last 8 | Out-String)
    $script:Failures += "命令失败: $($Args -join ' ')"
  }
  return @{ Code = $code; Out = ($out | Out-String) }
}

function Test-Port([int]$P) {
  try {
    $client = New-Object System.Net.Sockets.TcpClient
    $client.Connect("127.0.0.1", $P)
    $client.Close()
    return $true
  } catch { return $false }
}

$stamp = Get-Date -Format "yyyyMMdd-HHmmss"
$repo = Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path)
$report = Join-Path $repo "dist\accept-local-windows-$stamp.txt"

# ── 0. 选客户端 ────────────────────────────────────────────────────────────
if (-not $Exe) {
  $installed = Join-Path $env:LOCALAPPDATA "DeployFix\app\DeployFix\DeployFix.exe"
  if (Test-Path $installed) { $Exe = $installed }
  else { $Exe = "python -m deployfix" }
}
$script:ExeParts = $Exe -split "\s+"

Say "Windows 原生「本地/脚本形态」验收"
Say "时间：$stamp"
Say "客户端：$Exe"
Say "报告：$report"
Say ""
Say "=== 1. 身份与版本（必须是 Windows 原生，不是 WSL）==="
$ver = Invoke-DF @("version")
Say ("  " + ($ver.Out.Trim()))
Check "版本输出含 DeployFix" ($ver.Out -match "DeployFix") $true

# ── 2. 临时工程：一个真能跑的本地服务 + 脚本形态入口 ──────────────────────
$proj = Join-Path ([System.IO.Path]::GetTempPath()) "dsh-accept-$stamp"
New-Item -ItemType Directory -Path $proj -Force | Out-Null
Say ""
Say "=== 2. 临时工程（$proj）==="

$serverPy = @"
import http.server, socketserver, sys
PORT = int(sys.argv[1]) if len(sys.argv) > 1 else $Port
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = b"deployfix-accept-ok"
        self.send_response(200); self.send_header("Content-Length", str(len(body)))
        self.end_headers(); self.wfile.write(body)
    def log_message(self, *a): pass
with socketserver.TCPServer(("127.0.0.1", PORT), H) as httpd:
    print(f"serving on {PORT}", flush=True)
    httpd.serve_forever()
"@
Set-Content -Path (Join-Path $proj "app.py") -Value $serverPy -Encoding utf8
Set-Content -Path (Join-Path $proj "requirements.txt") -Value "" -Encoding utf8
# 脚本形态入口（Windows 原生）：.ps1 用包装形式（v0.28.0 的坑：-File 会吞掉退出码）
Set-Content -Path (Join-Path $proj "deploy.ps1") -Value @"
Write-Output "deploy.ps1 start"
`$env:PORT = "$Port"
Start-Process -FilePath "python" -ArgumentList "app.py","$Port" -WindowStyle Hidden
Write-Output "started"
"@ -Encoding utf8
Say "  写入 app.py / requirements.txt / deploy.ps1"

# ── 3. 自检（本机环境；LLM 不可达属预期，不算失败）────────────────────────
Say ""
Say "=== 3. 环境自检 selfcheck（LLM 不可达是预期：本脚本验的是不依赖 LLM 的那半条链）==="
$sc = Invoke-DF @("selfcheck", "--no-fix") -AllowFail
$scTail = ($sc.Out -split "`n" | Where-Object { $_ -match "执行环境|docker|端口|资源|LLM|镜像" } | Select-Object -First 8) -join "`n"
Say $scTail
Check "自检提到了执行环境" ($sc.Out -match "执行环境") $true
Check "自检没有把 Windows 判成需要 WSL 的 Linux 容器环境" ($sc.Out -notmatch "Docker 镜像里是 Linux 容器") $true

# ── 4. 检查清单：init + 首次执行（服务还没起 → 端口应 CLOSED）─────────────
Say ""
Say "=== 4. 检查清单（check --init 生成 + 首次执行）==="
$init = Invoke-DF @("check", "--init", $proj) -AllowFail
Say ($init.Out.Trim() | Select-Object -First 3)
$first = Invoke-DF @("check", $proj) -AllowFail
Say $first.Out.Trim()
Check "生成清单成功" (Test-Path (Join-Path $proj "deployfix-check.yml")) $true
$closedBefore = -not (Test-Port $Port)
Check "启动前端口是关的（基准）" $closedBefore $true

# ── 5. 用**平台正确的方式**启动脚本形态 ───────────────────────────────────
Say ""
Say "=== 5. 按平台启动项目脚本（shellenv 分流：Windows 上 .ps1 走包装形式）==="
$planPy = @"
import json, sys
sys.path.insert(0, r"$repo\src")
from deployfix import shellenv
plan = shellenv.script_argv(r"$proj\deploy.ps1")
print(json.dumps({"ok": plan.ok, "kind": plan.kind, "argv": plan.argv}, ensure_ascii=False))
"@
$planFile = Join-Path $proj "plan.py"
Set-Content -Path $planFile -Value $planPy -Encoding utf8
$planOut = & python $planFile 2>&1 | Out-String
Say "  计划：$($planOut.Trim())"
$planJson = $planOut | ConvertFrom-Json
Check "脚本计划可跑" $planJson.ok $true
Check "用 PowerShell 包装形式（不是 -File）" (($planJson.argv -join " ") -match "& '" ) $true
Check "计划里没有 -File" (($planJson.argv -join " ") -notmatch "-File") $true

Say "  执行计划（真启动服务）…"
# 同样判空：计划 argv 至少 3 个元素（exe + 参数…），但别依赖"至少两个"的假设
$planArgv = @($planJson.argv)
$planRest = if ($planArgv.Count -gt 1) { $planArgv[1..($planArgv.Count - 1)] } else { @() }
& $planArgv[0] @planRest | Out-Null
$script:Commands += ($planArgv -join " ")
$opened = $false
for ($i = 0; $i -lt 20; $i++) {
  Start-Sleep -Milliseconds 700
  if (Test-Port $Port) { $opened = $true; break }
}
Check "服务起来了（端口 OPEN）" $opened $true

# ── 6. 再跑一次 check：探针必须转成通过 ───────────────────────────────────
Say ""
Say "=== 6. 服务在跑 → 检查探针应通过 ==="
$second = Invoke-DF @("check", $proj) -AllowFail
Say ($second.Out.Trim() | Select-Object -Last 12)
$httpOk = $false
try {
  $resp = Invoke-WebRequest -Uri "http://127.0.0.1:$Port/" -TimeoutSec 5 -UseBasicParsing
  $httpOk = ($resp.StatusCode -eq 200 -and $resp.Content -match "deployfix-accept-ok")
} catch { }
Check "HTTP 探针拿到 200 + 预期内容" $httpOk $true
Check "check 退出码为 0（探针全过）" $second.Code 0

# ── 7. 收尾：停服务、端口回落、清理 ──────────────────────────────────────
Say ""
Say "=== 7. 收尾 ==="
$killed = 0
Get-CimInstance Win32_Process -Filter "Name='python.exe'" | ForEach-Object {
  if ($_.CommandLine -and $_.CommandLine -match "app\.py") {
    Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue
    $killed++
  }
}
Say "  停掉 $killed 个服务进程"
Start-Sleep -Seconds 2
Check "端口已回落（CLOSED）" (-not (Test-Port $Port)) $true

Say ""
Say "=== 8. 断言：全程没有用 WSL ==="
$usedWsl = $script:Commands | Where-Object { $_ -match "\bwsl\b" }
Check "没有一条命令用到 wsl" ($usedWsl.Count -eq 0) $true
Say "  执行过的命令："
$script:Commands | ForEach-Object { Say "    $_" }

if (-not $Keep) { Remove-Item -Path $proj -Recurse -Force -ErrorAction SilentlyContinue }
Say ""
Say "=============================================================="
if ($script:Failures.Count -eq 0) { Say "结论：全部通过（Windows 原生 local/脚本形态可部署、可验证）" }
else { Say "结论：有失败项 → $($script:Failures -join '；')" }
Say "报告：$report"
Say "=============================================================="

New-Item -ItemType Directory -Path (Split-Path -Parent $report) -Force | Out-Null
$script:Log | Set-Content -Path $report -Encoding utf8
if ($script:Failures.Count -gt 0) { exit 1 } else { exit 0 }
