# Native Windows staging for the bundled openJiuwen runtime.
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
$repo = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
$base = if ($env:PYTHON_BASE) {
    if ($env:PYTHON_BASE -match '^[A-Za-z]:\\') {
        $env:PYTHON_BASE
    } else {
        wsl.exe --exec wslpath -u $env:PYTHON_BASE
    }
} else {
    'C:\Users\22768\AppData\Local\Programs\Python\Python311'
}
$base = $base.Trim()
$venv = Join-Path $repo 'integrations\jiuwen\python\.venv'
$site = Join-Path $venv 'Lib\site-packages'
$runtime = Join-Path $repo 'dist\gobuild\jiuwen-runtime'
$ojwSource = Join-Path $repo 'integrations\jiuwen\python\ojw'
$runtimeMcp = Join-Path $runtime 'deployfix-mcp.exe'
$mcp = if ($env:DEPLOYFIX_MCP_EXE) {
    [IO.Path]::GetFullPath($env:DEPLOYFIX_MCP_EXE)
} elseif ((Test-Path -LiteralPath $runtimeMcp -PathType Leaf) -and
    $env:RUNTIME_ARCHIVE_RESUME -eq '1') {
    $runtimeMcp
} else {
    Join-Path $repo 'integrations\jiuwen\deployfix-mcp.exe'
}
$buildInfo = Join-Path $runtime 'BUILD-INFO.txt'
$resumeArchive = if ($env:RUNTIME_ARCHIVE_RESUME -eq '1') {
    (Test-Path -LiteralPath (Join-Path $runtime 'python\python.exe') -PathType Leaf) -and
    (Test-Path -LiteralPath (Join-Path $runtime 'python\Lib\site-packages\openjiuwen')) -and
    (Test-Path -LiteralPath (Join-Path $runtime 'ojw\__init__.py') -PathType Leaf) -and
    (Test-Path -LiteralPath $mcp -PathType Leaf)
} else {
    $false
}

if (-not (Test-Path -LiteralPath (Join-Path $base 'python.exe'))) {
    throw "missing Python 3.11 runtime: $base\python.exe"
}
if (-not (Test-Path -LiteralPath (Join-Path $venv 'pyvenv.cfg'))) {
    throw "missing integration virtual environment: $venv"
}
if (-not (Test-Path -LiteralPath (Join-Path $site 'openjiuwen'))) {
    throw "openJiuwen is not installed in $site"
}
if (-not (Test-Path -LiteralPath (Join-Path $ojwSource '__init__.py'))) {
    throw "missing ojw runtime: $ojwSource"
}
if (-not (Test-Path -LiteralPath $mcp)) {
    throw "missing deployfix-mcp executable: $mcp"
}

function Remove-SafeTree([string]$path) {
    if (-not (Test-Path -LiteralPath $path)) {
        return
    }
    $resolved = (Resolve-Path -LiteralPath $path).Path
    if ($resolved -ne [IO.Path]::GetFullPath($path)) {
        throw "unexpected path: $resolved"
    }
    Remove-Item -LiteralPath $resolved -Recurse -Force
}

if ($resumeArchive) {
    Write-Host '-- reusing validated runtime staging'
} else {
    Remove-SafeTree $runtime
    New-Item -ItemType Directory -Force -Path (Join-Path $runtime 'python\Lib') -ErrorAction Stop |
        Out-Null

    Write-Host '-- staging Python 3.11'
    Copy-Item -LiteralPath @(
        (Join-Path $base 'python.exe'),
        (Join-Path $base 'python3.dll'),
        (Join-Path $base 'python311.dll'),
        (Join-Path $base 'vcruntime140.dll'),
        (Join-Path $base 'vcruntime140_1.dll')
    ) -Destination (Join-Path $runtime 'python')
    Copy-Item -LiteralPath (Join-Path $base 'DLLs') -Destination (Join-Path $runtime 'python') -Recurse
    Copy-Item -Path (Join-Path $base 'Lib\*') -Destination (Join-Path $runtime 'python\Lib') -Recurse

    Write-Host '-- staging openJiuwen dependencies'
    New-Item -ItemType Directory -Force -Path (Join-Path $runtime 'python\Lib\site-packages') |
        Out-Null
    Copy-Item -Path (Join-Path $site '*') -Destination (
        Join-Path $runtime 'python\Lib\site-packages') -Recurse -Force
}

Write-Host '-- removing editable installs, build tools, and unrelated packages'
$packages = @(
    'DeployFix.exe',
    'PySide6', 'PySide6-*.dist-info', 'shiboken6', 'shiboken6-*.dist-info',
    'cv2', 'opencv_python-*.dist-info', 'opencv_python_headless-*.dist-info',
    'imageio_ffmpeg', 'imageio_ffmpeg-*.dist-info',
    'av', 'av-*.dist-info', 'av.libs',
    'ctranslate2', 'ctranslate2-*.dist-info',
    'build', 'build-*.dist-info',
    'PyInstaller', 'pyinstaller-*.dist-info',
    'pyinstaller_hooks_contrib', 'pyinstaller_hooks_contrib-*.dist-info',
    'rapidocr_onnxruntime', 'rapidocr_onnxruntime-*.dist-info',
    'matplotlib', 'matplotlib-*.dist-info', 'mpl_toolkits',
    'kubernetes', 'kubernetes-*.dist-info',
    'volcenginesdk*', 'volcenginesdk_*-*.dist-info',
    'capstone', 'capstone-*.dist-info',
    'pikepdf', 'pikepdf.libs', 'pikepdf-*.dist-info',
    'tcl86t.dll', 'tk86t.dll', '_tkinter.pyd', 'tkinter', 'tcl', 'tkdnd2.8'
)
$removalRoots = @(
    (Join-Path $runtime 'python\Lib\site-packages'),
    (Join-Path $runtime 'python\Lib'),
    (Join-Path $runtime 'python\DLLs')
)
$siteRoot = Join-Path $runtime 'python\Lib\site-packages'
foreach ($root in $removalRoots) {
    Get-ChildItem -LiteralPath $root -Filter '__editable__*' `
        -Force -ErrorAction SilentlyContinue |
        ForEach-Object { Remove-SafeTree $_.FullName }
    foreach ($pattern in $packages) {
        Get-ChildItem -LiteralPath $root -Filter $pattern -Force -ErrorAction SilentlyContinue |
            ForEach-Object { Remove-SafeTree $_.FullName }
    }
}
if (-not (Test-Path -LiteralPath (Join-Path $siteRoot 'pandas\__init__.py') -PathType Leaf) -or
    -not (Test-Path -LiteralPath (Join-Path $siteRoot 'pandas.libs') -PathType Container) -or
    -not (Test-Path -LiteralPath (Join-Path $siteRoot 'pandas-3.1.2.dist-info') -PathType Container)) {
    throw 'runtime is missing pandas, which the openJiuwen sandbox adapter imports'
}
$bytecodeRoots = @(
    $siteRoot,
    (Join-Path $runtime 'python\Lib\__pycache__')
)
foreach ($root in $bytecodeRoots) {
    Get-ChildItem -LiteralPath $root -Filter '__editable__*' `
        -Force -ErrorAction SilentlyContinue |
        ForEach-Object { Remove-SafeTree $_.FullName }
}
Get-ChildItem -LiteralPath $siteRoot -Filter '__editable__*' `
    -Force -Recurse -ErrorAction SilentlyContinue |
    ForEach-Object { Remove-SafeTree $_.FullName }
foreach ($pattern in @(
    'pip', 'pip-*.dist-info',
    'pytest', 'pytest-*.dist-info',
    '_pytest', 'iniconfig', 'iniconfig-*.dist-info',
    'pluggy', 'pluggy-*.dist-info',
    'deployfix_ojw-*.dist-info'
)) {
    Get-ChildItem -LiteralPath $siteRoot -Filter $pattern -Force -ErrorAction SilentlyContinue |
        ForEach-Object { Remove-SafeTree $_.FullName }
}

Write-Host '-- normalizing duplicate distributions against the integration venv'
$baseSite = Join-Path $base 'Lib\site-packages'
function Get-DistributionName([string]$DistInfoName) {
    $stem = $DistInfoName -replace '\.dist-info$', ''
    $idx = $stem.LastIndexOf('-')
    if ($idx -le 0) { return $stem.ToLowerInvariant() }
    return $stem.Substring(0, $idx).ToLowerInvariant()
}
foreach ($devDist in @(Get-ChildItem -LiteralPath $siteRoot -Filter '*.dist-info' -Directory -Force -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -match '\.dev\d*\.dist-info$' })) {
    $devBase = Get-DistributionName $devDist.Name
    Remove-SafeTree $devDist.FullName
    Get-ChildItem -LiteralPath $siteRoot -Force -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -ieq ($devBase + '.pth') } |
        ForEach-Object { Remove-SafeTree $_.FullName }
}
$runtimeDistMap = @{}
foreach ($d in Get-ChildItem -LiteralPath $siteRoot -Filter '*.dist-info' -Directory -Force -ErrorAction SilentlyContinue) {
    $n = Get-DistributionName $d.Name
    if (-not $runtimeDistMap.ContainsKey($n)) { $runtimeDistMap[$n] = @() }
    $runtimeDistMap[$n] += $d
}
$restoredDistributions = @()
foreach ($vd in Get-ChildItem -LiteralPath $site -Filter '*.dist-info' -Directory -Force -ErrorAction SilentlyContinue) {
    $n = Get-DistributionName $vd.Name
    if (-not $runtimeDistMap.ContainsKey($n)) { continue }
    $present = @($runtimeDistMap[$n] | ForEach-Object Name)
    if ($present.Count -eq 1 -and $present[0] -eq $vd.Name) { continue }
    $payloadRoot = $site
    $hasVenvPayload = @(
        Get-ChildItem -LiteralPath $site -Force -ErrorAction SilentlyContinue | Where-Object {
            $_.Name -ne $vd.Name -and (
                $_.Name -ieq $n -or
                $_.Name -ieq ($n + '.libs') -or
                $_.Name -ieq ($n -replace '_', '-') -or
                $_.Name -ieq (($n -replace '_', '-') + '.libs') -or
                ($_.Name -like ($n + '.*') -and $_.Name -notlike '*.dist-info')
            )
        }
    ).Count -gt 0
    if (-not $hasVenvPayload) { $payloadRoot = $baseSite }
    foreach ($old in $runtimeDistMap[$n]) { Remove-SafeTree $old.FullName }
    foreach ($pkg in Get-ChildItem -LiteralPath $payloadRoot -Force -ErrorAction SilentlyContinue | Where-Object {
        $_.Name -ne $vd.Name -and (
            $_.Name -ieq $n -or
            $_.Name -ieq ($n + '.libs') -or
            $_.Name -ieq ($n -replace '_', '-') -or
            $_.Name -ieq (($n -replace '_', '-') + '.libs') -or
            ($_.Name -like ($n + '.*') -and $_.Name -notlike '*.dist-info')
        )
    }) {
        $target = Join-Path $siteRoot $pkg.Name
        if (Test-Path -LiteralPath $target) { Remove-SafeTree $target }
        Copy-Item -LiteralPath $pkg.FullName -Destination $siteRoot -Recurse -Force -ErrorAction Stop
    }
    Copy-Item -LiteralPath $vd.FullName -Destination $siteRoot -Recurse -Force -ErrorAction Stop
    $restoredDistributions += $vd.BaseName
}
if ($restoredDistributions.Count -gt 0) {
    Write-Host ("   restored venv versions: " + (($restoredDistributions | Sort-Object) -join ', '))
}
$duplicateDists = @(
    Get-ChildItem -LiteralPath $siteRoot -Filter '*.dist-info' -Directory -Force -ErrorAction SilentlyContinue |
        Group-Object { Get-DistributionName $_.Name } |
        Where-Object Count -gt 1
)
if ($duplicateDists.Count -gt 0) {
    throw "runtime still contains duplicate distributions: $(($duplicateDists | ForEach-Object { $_.Name + '=' + (($_.Group | ForEach-Object Name) -join '/') }) -join '; ')"
}
Write-Host '-- duplicate distribution normalization passed'

$staleNumPyOneExtras = @('pyarrow', 'apache_beam', 'apache_flink', 'apache_flink_libraries')
foreach ($extra in $staleNumPyOneExtras) {
    $extraPatterns = @($extra, ($extra + '-*.dist-info'), ($extra + '.libs'))
    foreach ($pattern in $extraPatterns) {
        Get-ChildItem -LiteralPath $siteRoot -Filter $pattern -Force -ErrorAction SilentlyContinue |
            ForEach-Object { Remove-SafeTree $_.FullName }
    }
}
$runtimeNumpyProbe = Join-Path $runtime 'python\python.exe'
$probe = & $runtimeNumpyProbe -c "import numpy, pandas, chromadb, openjiuwen; print('numpy=' + numpy.__version__)" 2>&1
if ($LASTEXITCODE -ne 0 -or -not ($probe -match 'numpy=2\.')) {
    throw "runtime dependency probe failed: $probe"
}
Write-Host "   runtime dependency probe passed: $(($probe | Select-Object -Last 1))"

Write-Host '-- copying ojw, MCP binary, and build metadata'
if (Test-Path -LiteralPath (Join-Path $runtime 'ojw')) {
    Remove-SafeTree (Join-Path $runtime 'ojw')
}
Copy-Item -LiteralPath $ojwSource -Destination $runtime -Recurse -ErrorAction Stop
Copy-Item -LiteralPath (Join-Path $repo 'integrations\jiuwen\python\pyproject.toml') `
    -Destination $runtime -ErrorAction Stop
$runtimePyproject = Join-Path $runtime 'pyproject.toml'
$runtimePyprojectText = Get-Content -LiteralPath $runtimePyproject -Raw
if ($runtimePyprojectText -notmatch '(?m)^version\s*=\s*"([^"]+)"') {
    throw 'runtime pyproject is missing its version'
}
$ojwVersion = $Matches[1]
$runtimePyprojectText = $runtimePyprojectText -replace `
    '(?m)^version\s*=\s*"[^"]+"', 'version = "0.1.0"'
Set-Content -LiteralPath $runtimePyproject -Value $runtimePyprojectText -NoNewline
Get-ChildItem -LiteralPath (Join-Path $runtime 'ojw') -Recurse -Force |
    Where-Object { $_.Name -eq '__pycache__' -or $_.Extension -in @('.pyc', '.pyo') } |
    Sort-Object { $_.FullName.Length } -Descending |
    ForEach-Object { Remove-SafeTree $_.FullName }
$referenceExtensions = @(
    '.pth', '.py', '.pyc', '.toml', '.json', '.txt')
$rg = Get-Command rg.exe -CommandType Application -ErrorAction SilentlyContinue |
    Select-Object -First 1
if (-not $rg) {
    throw 'rg.exe is required for the runtime source-isolation check'
}
$referenceFiles = Get-ChildItem -LiteralPath $siteRoot -Recurse -Force -File |
    Where-Object {
        $_.Extension -in $referenceExtensions -or
        $_.Name -like '__editable__*' -or $_.Name -eq 'RECORD'
    }
$maxFileBytes = 50MB
$oversized = $referenceFiles | Where-Object { $_.Length -gt $maxFileBytes }
if ($oversized) {
    throw "runtime source-isolation check has an oversized text file: $($oversized[0].FullName)"
}
$sitePrefix = $siteRoot.TrimEnd('\') + '\'
Push-Location $siteRoot
try {
    $references = $referenceFiles | ForEach-Object {
        $_.FullName.Substring($sitePrefix.Length)
    }
    if ($references) {
        $sourcePath = [IO.Path]::GetFullPath($repo)
        Push-Location $siteRoot
        try {
            $match = $references | & $rg.Source -a -l -F $sourcePath `
                --files-with-matches --no-messages
        } finally {
            Pop-Location
        }
        if ($match) {
            throw "runtime site-packages contains a workspace source reference: $($match | Select-Object -First 1)"
        }
    }
} finally {
    Pop-Location
}
Get-ChildItem -LiteralPath $siteRoot -Recurse -Force -File |
    Where-Object { $_.Name -like '__editable__*' } |
    Select-Object -First 1 |
    ForEach-Object { throw "runtime contains editable-install residue: $($_.FullName)" }
Write-Host '-- runtime source-isolation check passed'

Write-Host '-- normalizing duplicate filelock distributions'
$filelockDists = @(
    Get-ChildItem -LiteralPath $siteRoot -Filter 'filelock-*.dist-info' `
        -Directory -Force -ErrorAction SilentlyContinue |
        Sort-Object LastWriteTime -Descending
)
if ($filelockDists.Count -gt 1) {
    $keep = $filelockDists[0]
    $drop = $filelockDists | Select-Object -Skip 1
    foreach ($dist in $drop) {
        Remove-SafeTree $dist.FullName
    }
    Write-Host "   removed stale metadata: $(($drop | ForEach-Object BaseName) -join ', ')"
    Write-Host "   retained metadata: $($keep.BaseName)"
}
$filelockVersions = @(
    Get-ChildItem -LiteralPath $siteRoot -Filter 'filelock-*.dist-info' `
        -Directory -Force -ErrorAction SilentlyContinue
)
if ($filelockVersions.Count -gt 1) {
    throw 'runtime contains duplicate filelock distributions'
}
$venvFilelockDists = @(
    Get-ChildItem -LiteralPath (Join-Path $venv 'Lib\site-packages') `
        -Filter 'filelock-*.dist-info' -Directory -Force -ErrorAction SilentlyContinue
)
$venvFilelock = Join-Path $venv 'Lib\site-packages\filelock'
if ($venvFilelockDists.Count -ne 1 -or
    -not (Test-Path -LiteralPath (Join-Path $venvFilelock '__init__.py') -PathType Leaf)) {
    throw 'integration virtual environment does not have exactly one complete filelock package'
}
$requiredFilelock = $venvFilelockDists[0]
if ($filelockDists.Count -ne 1 -or
    $filelockDists[0].Name -ne $requiredFilelock.Name) {
    foreach ($dist in $filelockDists) {
        Remove-SafeTree $dist.FullName
    }
    Remove-SafeTree (Join-Path $siteRoot 'filelock')
    Copy-Item -LiteralPath $venvFilelock -Destination $siteRoot -Recurse -ErrorAction Stop
    Copy-Item -LiteralPath $requiredFilelock.FullName -Destination $siteRoot `
        -Recurse -ErrorAction Stop
    Write-Host "   restored integration version: $($requiredFilelock.BaseName)"
}
$filelockDists = @(
    Get-ChildItem -LiteralPath $siteRoot -Filter 'filelock-*.dist-info' `
        -Directory -Force -ErrorAction SilentlyContinue
)
if ($filelockDists.Count -ne 1 -or $filelockDists[0].Name -ne $requiredFilelock.Name) {
    throw "runtime contains an incompatible filelock distribution: $(($filelockDists | ForEach-Object Name) -join ', ')"
}
$starletteDists = @(
    Get-ChildItem -LiteralPath $siteRoot -Filter 'starlette-*.dist-info' `
        -Directory -Force -ErrorAction SilentlyContinue
)
$venvStarletteDists = @(
    Get-ChildItem -LiteralPath (Join-Path $venv 'Lib\site-packages') `
        -Filter 'starlette-*.dist-info' -Directory -Force -ErrorAction SilentlyContinue
)
$venvStarlette = Join-Path $venv 'Lib\site-packages\starlette'
if ($venvStarletteDists.Count -ne 1 -or
    -not (Test-Path -LiteralPath (Join-Path $venvStarlette '__init__.py') -PathType Leaf)) {
    throw 'integration virtual environment does not have exactly one complete starlette package'
}
$requiredStarlette = $venvStarletteDists[0]
if ($starletteDists.Count -ne 1 -or
    $starletteDists[0].Name -ne $requiredStarlette.Name) {
    foreach ($dist in $starletteDists) {
        Remove-SafeTree $dist.FullName
    }
    Remove-SafeTree (Join-Path $siteRoot 'starlette')
    Copy-Item -LiteralPath $venvStarlette -Destination $siteRoot -Recurse -ErrorAction Stop
    Copy-Item -LiteralPath $requiredStarlette.FullName -Destination $siteRoot `
        -Recurse -ErrorAction Stop
    Write-Host "   restored integration starlette: $($requiredStarlette.BaseName)"
}
$starletteDists = @(
    Get-ChildItem -LiteralPath $siteRoot -Filter 'starlette-*.dist-info' `
        -Directory -Force -ErrorAction SilentlyContinue
)
if ($starletteDists.Count -ne 1 -or
    $starletteDists[0].Name -ne $requiredStarlette.Name) {
    throw "runtime contains an incompatible starlette distribution: $(($starletteDists | ForEach-Object Name) -join ', ')"
}
$fastapiPackages = @(
    Get-ChildItem -LiteralPath $siteRoot -Filter 'fastapi*' -Force -ErrorAction SilentlyContinue
)
$venvFastapiPackages = @(
    Get-ChildItem -LiteralPath (Join-Path $venv 'Lib\site-packages') `
        -Filter 'fastapi*' -Force -ErrorAction SilentlyContinue
)
$venvFastapiDists = @(
    Get-ChildItem -LiteralPath (Join-Path $venv 'Lib\site-packages') `
        -Filter 'fastapi-*.dist-info' -Directory -Force -ErrorAction SilentlyContinue
)
$baseSite = Join-Path $base 'Lib\site-packages'
$baseFastapiDists = @(
    Get-ChildItem -LiteralPath $baseSite -Filter 'fastapi-*.dist-info' `
        -Directory -Force -ErrorAction SilentlyContinue
)
$runtimeFastapiDists = @(
    Get-ChildItem -LiteralPath $siteRoot -Filter 'fastapi-*.dist-info' `
        -Directory -Force -ErrorAction SilentlyContinue
)
$fastapiSource = if ($venvFastapiDists.Count -eq 1 -and
    $baseFastapiDists.Count -eq 1) {
    if ($venvFastapiDists[0].Name -ne $baseFastapiDists[0].Name) {
        throw 'the base and integration environments contain different FastAPI versions'
    }
    Join-Path $venv 'Lib\site-packages'
} elseif ($venvFastapiDists.Count -eq 1) {
    Join-Path $venv 'Lib\site-packages'
} elseif ($baseFastapiDists.Count -eq 1) {
    $baseSite
}
if ($fastapiSource) {
    $requiredFastapi = @(
        Get-ChildItem -LiteralPath $fastapiSource -Filter 'fastapi-*.dist-info' `
            -Directory -Force -ErrorAction Stop
    )[0]
    if ($runtimeFastapiDists.Count -ne 1 -or
        $runtimeFastapiDists[0].Name -ne $requiredFastapi.Name) {
        foreach ($package in $fastapiPackages) {
            Remove-SafeTree $package.FullName
        }
        $sourceFastapiPackages = @(
            Get-ChildItem -LiteralPath $fastapiSource -Filter 'fastapi*' -Force `
                -ErrorAction Stop
        )
        foreach ($package in $sourceFastapiPackages) {
            Copy-Item -LiteralPath $package.FullName -Destination $siteRoot -Recurse `
                -Force -ErrorAction Stop
        }
        Write-Host "   restored unique FastAPI closure: $($requiredFastapi.BaseName)"
    }
} elseif ($runtimeFastapiDists.Count -eq 1) {
    $requiredFastapi = $runtimeFastapiDists[0]
} elseif ($runtimeFastapiDists.Count -gt 1 -or $fastapiPackages.Count -gt 0) {
    throw "runtime contains incompatible FastAPI packages: $(($runtimeFastapiDists | ForEach-Object Name) -join ', ')"
} else {
    throw 'runtime has no FastAPI distribution'
}
    $env:PYTHONPATH = "$runtime;$siteRoot"
$env:PYTHONNOUSERSITE = '1'
$runtimePython = Join-Path $runtime 'python\python.exe'
$versionCheckScript = Join-Path $env:TEMP 'runtime-version-check.py'
@"
import fastapi
import importlib.metadata as metadata
import starlette
import filelock

names = {'fastapi', 'starlette', 'filelock'}
rows = [
    ((dist.metadata['Name'] or '').lower(), dist.version)
    for dist in metadata.distributions()
    if (dist.metadata['Name'] or '').lower() in names
]
duplicates = sorted(
    name for name in names
    if sum(row[0] == name for row in rows) != 1
)
assert not duplicates, 'duplicate or missing distributions: ' + repr(duplicates)
versions = dict(rows)
assert fastapi.__version__ == versions['fastapi'], (
    fastapi.__version__, versions['fastapi'], fastapi.__file__)
assert starlette.__version__ == versions['starlette'], (
    starlette.__version__, versions['starlette'], starlette.__file__)
assert filelock.__version__ == versions['filelock'], (
    filelock.__version__, versions['filelock'], filelock.__file__)
import openjiuwen
import pandas
import aiosqlite
print(
    "runtime-imports-ok",
    filelock.__version__,
    starlette.__version__,
    fastapi.__version__,
)
print(versions['fastapi'], versions['starlette'], versions['filelock'])
"@ | Set-Content -LiteralPath $versionCheckScript -Encoding utf8
$versionOutput = @(& $runtimePython $versionCheckScript)
if ($LASTEXITCODE -ne 0) {
    Remove-Item -LiteralPath $versionCheckScript -Force `
        -ErrorAction SilentlyContinue
    throw "staged runtime distribution check failed with exit code $LASTEXITCODE"
}
Remove-Item -LiteralPath $versionCheckScript -Force
$versionCheck = $versionOutput | Select-Object -Last 1
$actualVersions = @($versionCheck.Trim() -split ' ', 3)
$expectedVersions = @()
$expectedVersions += $requiredFastapi.BaseName `
    -replace '^fastapi-', '' -replace '\.dist-info$', ''
$expectedVersions += $requiredStarlette.BaseName `
    -replace '^starlette-', '' -replace '\.dist-info$', ''
$expectedVersions += $requiredFilelock.BaseName `
    -replace '^filelock-', '' -replace '\.dist-info$', ''
if (($actualVersions -join ' ') -ne ($expectedVersions -join ' ')) {
    throw "runtime dependency versions are inconsistent: combined='$versionCheck' expected='$($expectedVersions -join ' ')'"
}
Write-Host "   dependency versions: FastAPI=$($expectedVersions[0]) Starlette=$($expectedVersions[1]) filelock=$($expectedVersions[2])"
$archive = Join-Path $runtime 'jiuwen-runtime.zip'
if (Test-Path -LiteralPath $archive) {
    Remove-Item -LiteralPath $archive -Force
}
$mcpInRuntime = Join-Path $runtime 'deployfix-mcp.exe'
$mcpTemp = Join-Path $runtime 'deployfix-mcp.archive.exe'
Copy-Item -LiteralPath $mcp -Destination $mcpTemp -Force -ErrorAction Stop
$openJiuwenVersion = '0.1.21'
@"
DeployFix openJiuwen runtime
Python: 3.11
openJiuwen: $openJiuwenVersion
DeployFix OJW: $ojwVersion
Built UTC: $([DateTime]::UtcNow.ToString('yyyy-MM-ddTHH:mm:ssZ'))
Source HEAD: $(git -C $repo rev-parse --short HEAD)
Source changes: $(@(git -C $repo status --porcelain).Count)
Runtime ZIP: $([IO.Path]::GetFileName($archive))
"@ | Set-Content -LiteralPath $buildInfo -Encoding ascii

Write-Host '-- archiving runtime once, into a drive-backed temporary directory'
$driveRoot = [IO.Path]::GetPathRoot($runtime)
$archive = Join-Path $runtime 'jiuwen-runtime.zip'
try {
    if (Test-Path -LiteralPath $archive) {
        Remove-Item -LiteralPath $archive -Force
    }
    & 'C:\Program Files\dotnet\dotnet.exe' run --project `
        (Join-Path $PSScriptRoot 'runtime-zip\runtime-zip.csproj') `
        --configuration Release -- `
        --source $runtime --destination $archive --mcp $mcp
    if ($LASTEXITCODE -ne 0) {
        throw "runtime ZIP creation failed with exit code $LASTEXITCODE"
    }
    # The runtime-zip project validates required entries before publishing.
} catch {
    if (Test-Path -LiteralPath $archive) {
        try {
            $zip = [IO.Compression.ZipFile]::OpenRead($archive)
            $reader = [IO.StreamReader]::new(
                $zip.Entries[0].Open(), [Text.Encoding]::UTF8)
            try {
                $reader.ReadToEnd() | Out-Null
            } finally {
                $reader.Dispose()
            }
        } catch {
            Remove-Item -LiteralPath $archive -Force
        } finally {
            if ($zip) {
                $zip.Dispose()
            }
        }
    }
    throw
}

if ($env:RUNTIME_ARCHIVE_COPY -eq '1') {
    return
}
$archiveSize = (Get-Item -LiteralPath $archive).Length
if ($archiveSize -lt 100MB) {
    throw "runtime archive is unexpectedly small: $archiveSize bytes"
}
Write-Host ("RUNTIME_ARCHIVE {0} {1:N0} bytes" -f $archive, $archiveSize)

