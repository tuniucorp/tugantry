param(
    [Parameter(Mandatory = $true)][string]$ManifestPath,
    [Parameter(Mandatory = $true)][string]$InstallerPath,
    [Parameter(Mandatory = $true)][string]$InstallDirectory,
    [Parameter(Mandatory = $true)][string]$OutputPath
)

$ErrorActionPreference = 'Stop'
$osArchitecture = $env:PROCESSOR_ARCHITEW6432
if (!$osArchitecture) { $osArchitecture = $env:PROCESSOR_ARCHITECTURE }
if ([Environment]::OSVersion.Platform -ne 'Win32NT' -or
    [Environment]::OSVersion.Version.Major -lt 10 -or $osArchitecture -ne 'AMD64') {
    throw 'Windows 10/11 x64 is required.'
}
if (Test-Path -LiteralPath $OutputPath) { throw 'OutputPath already exists; use a new evidence file.' }
$manifest = Get-Content -LiteralPath $ManifestPath -Raw -Encoding UTF8 | ConvertFrom-Json
if ($manifest.schemaVersion -ne 1 -or $manifest.version -cne '0.4.2' -or
    $manifest.target -cne 'x86_64-pc-windows-msvc' -or
    $manifest.sourceCommit -cnotmatch '^[a-f0-9]{40}$' -or
    $manifest.installer.name -cne 'connector-0.4.2-windows10-x64-setup.exe') {
    throw 'Invalid build manifest.'
}
$expectedNames = @('tugantry-connector.exe', 'frpc.exe', 'agent-browser.exe')
$files = @($manifest.installedFiles)
if ($files.Count -ne 3 -or @(Compare-Object $expectedNames @($files.name) -CaseSensitive).Count -ne 0) {
    throw 'Manifest must contain exactly the main program and both sidecars.'
}
if ($manifest.installer.sha256 -notmatch '^[a-fA-F0-9]{64}$') { throw 'Invalid installer digest.' }
$installerHash = (Get-FileHash -LiteralPath $InstallerPath -Algorithm SHA256).Hash.ToLowerInvariant()
if ($installerHash -ne $manifest.installer.sha256) { throw 'Installer SHA-256 mismatch.' }

$verified = @()
foreach ($name in $expectedNames) {
    $expected = $files | Where-Object { $_.name -ceq $name }
    if ($expected.sha256 -notmatch '^[a-fA-F0-9]{64}$' -or [long]$expected.bytes -le 0) {
        throw "Invalid manifest entry: $name"
    }
    $path = Join-Path $InstallDirectory $name
    $actual = Get-Item -LiteralPath $path
    if ($actual.PSIsContainer -or $actual.Length -ne [long]$expected.bytes) {
        throw "Installed file size mismatch: $name"
    }
    $digest = (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($digest -ne $expected.sha256) { throw "Installed file SHA-256 mismatch: $name" }
    $verified += [ordered]@{ name = $name; bytes = $actual.Length; sha256 = $digest }
}

$resourceTest = $null
if ($manifest.verification -or $manifest.buildMode -eq 'macos-cross') {
    $check = $manifest.verification
    if (!$check -or $check.path -cne 'verification/connector-resource-test.exe' -or
        $check.rendererDirectory -cne 'verification/renderer' -or
        $check.testName -cne 'release_assets_tests::packaged_frontend_matches_renderer' -or
        $check.sha256 -notmatch '^[a-fA-F0-9]{64}$' -or [long]$check.bytes -le 0) {
        throw 'Invalid Windows resource-test manifest.'
    }
    $delivery = Split-Path -Parent (Resolve-Path -LiteralPath $ManifestPath).Path
    $testPath = Join-Path $delivery $check.path
    $testFile = Get-Item -LiteralPath $testPath
    if ($testFile.PSIsContainer -or $testFile.Length -ne [long]$check.bytes -or
        (Get-FileHash -LiteralPath $testPath -Algorithm SHA256).Hash -ne $check.sha256) {
        throw 'Resource-test executable does not match the build manifest.'
    }
    $rendererPath = Join-Path $delivery $check.rendererDirectory
    $fixtures = @($manifest.renderer.files)
    if ($fixtures.Count -lt 4 -or @($fixtures.path | Select-Object -Unique).Count -ne $fixtures.Count -or
        @($fixtures | Where-Object { $_.path -ceq 'index.html' }).Count -ne 1 -or
        @(Get-ChildItem -LiteralPath $rendererPath -Recurse -File).Count -ne $fixtures.Count) {
        throw 'Invalid or incomplete renderer fixtures.'
    }
    foreach ($fixture in $fixtures) {
        if ($fixture.path -cnotmatch '^[A-Za-z0-9_./-]+$' -or
            @($fixture.path.Split('/') | Where-Object { $_ -in @('', '.', '..') }).Count -gt 0 -or
            $fixture.sha256 -notmatch '^[a-fA-F0-9]{64}$' -or [long]$fixture.bytes -le 0) {
            throw 'Invalid renderer fixture path or digest.'
        }
        $path = Join-Path $rendererPath $fixture.path
        $file = Get-Item -LiteralPath $path
        if ($file.PSIsContainer -or $file.Length -ne [long]$fixture.bytes -or
            (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash -ne $fixture.sha256) {
            throw "Renderer fixture mismatch: $($fixture.path)"
        }
    }
    $previousDirectory = $env:TUGANTRY_RENDERER_TEST_DIR
    $previousErrorAction = $ErrorActionPreference
    try {
        $env:TUGANTRY_RENDERER_TEST_DIR = (Resolve-Path -LiteralPath $rendererPath).Path
        # Capture native stderr on Windows PowerShell 5.1; check the exit code explicitly below.
        $ErrorActionPreference = 'Continue'
        $output = @(& $testPath $check.testName --ignored --exact --nocapture 2>&1 | ForEach-Object { "$_" })
        $code = $LASTEXITCODE
    } finally {
        $env:TUGANTRY_RENDERER_TEST_DIR = $previousDirectory
        $ErrorActionPreference = $previousErrorAction
    }
    $passed = @($output | Where-Object { $_ -ceq "test $($check.testName) ... ok" })
    if ($code -ne 0 -or $passed.Count -ne 1 -or
        ($output -join "`n") -notmatch 'test result: ok\. 1 passed; 0 failed; 0 ignored;') {
        $output | Write-Output
        throw 'Windows resource test must actually run and pass exactly 1 test.'
    }
    $resourceTest = [ordered]@{ status = 'passed'; testName = $check.testName; exitCode = $code
        executableSha256 = $check.sha256; output = $output }
}

$record = [ordered]@{
    schemaVersion = 1
    status = 'installed-file-hashes-verified'
    checkedAt = [DateTime]::UtcNow.ToString('o')
    sourceCommit = $manifest.sourceCommit
    version = $manifest.version
    windowsVersion = [Environment]::OSVersion.Version.ToString()
    buildManifestSha256 = (Get-FileHash -LiteralPath $ManifestPath -Algorithm SHA256).Hash.ToLowerInvariant()
    installerSha256 = $installerHash
    installedFiles = $verified
    resourceTest = $resourceTest
}
$record | ConvertTo-Json -Depth 6 | Set-Content -LiteralPath $OutputPath -Encoding UTF8
Write-Output 'Installed hashes and applicable resource checks passed. UI and functional acceptance are still required.'
