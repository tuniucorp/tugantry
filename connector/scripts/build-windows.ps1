param(
    [Parameter(Mandatory = $true)]
    [ValidatePattern('^[0-9a-fA-F]{40}$')]
    [string]$SourceCommit
)

$ErrorActionPreference = 'Stop'
if ([Environment]::OSVersion.Platform -ne 'Win32NT' -or
    [Environment]::OSVersion.Version.Major -lt 10 -or ![Environment]::Is64BitOperatingSystem) {
    throw 'Windows 10/11 x64 is required.'
}

Push-Location (Join-Path $PSScriptRoot '..')
try {
    # npm 提供 npm_execpath；Node 编排器无额外依赖，负责干净源码检查、构建及清单。
    & npm.cmd run build:windows -- $SourceCommit
    if ($LASTEXITCODE -ne 0) { throw "Windows build failed ($LASTEXITCODE)." }
} finally {
    Pop-Location
}
