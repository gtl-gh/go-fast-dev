# Local CI gate script (Windows PowerShell 5.1 compatible, ASCII-only to avoid PS5.1 BOM/codepage quirks)
Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$env:GOTOOLCHAIN = "auto"

Write-Host "==> 1. Check UTF-8 without BOM"
$bomFiles = @()
Get-ChildItem -Recurse -File | Where-Object {
    $_.FullName -notmatch '\\\.git\\' -and
    $_.Extension -in @('.go', '.md', '.yml', '.yaml', '.json', '.sql', '.ps1', '.txt')
} | ForEach-Object {
    $bytes = [System.IO.File]::ReadAllBytes($_.FullName)
    if ($bytes.Length -ge 3 -and $bytes[0] -eq 0xEF -and $bytes[1] -eq 0xBB -and $bytes[2] -eq 0xBF) {
        $bomFiles += $_.FullName
    }
}
if ($bomFiles.Count -gt 0) {
    Write-Error ("Found UTF-8 BOM files:`n" + ($bomFiles -join "`n"))
}

Write-Host "==> 2. Check gofmt"
$unfmt = gofmt -l .
if ($unfmt) {
    Write-Error ("Unformatted files:`n" + ($unfmt -join "`n"))
}

Write-Host "==> 3. Check go-admin-core/v2 import isolation"
$violations = @()
Get-ChildItem -Recurse -Filter "*.go" | ForEach-Object {
    $rel = $_.FullName.Substring((Get-Location).Path.Length + 1).Replace('\', '/')
    if ($rel -notmatch '^(adapter/goadmin|examples/goadmin)/') {
        $hits = Select-String -Path $_.FullName -Pattern 'github\.com/go-admin-team/go-admin-core/v2'
        if ($hits) {
            foreach ($h in $hits) {
                $violations += ("{0}:{1}: {2}" -f $rel, $h.LineNumber, $h.Line.Trim())
            }
        }
    }
}
if ($violations.Count -gt 0) {
    Write-Error ("Forbidden go-admin-core/v2 imports:`n" + ($violations -join "`n"))
}

Write-Host "==> 4. Run go vet ./..."
go vet ./...
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

if (Get-Command golangci-lint -ErrorAction SilentlyContinue) {
    Write-Host "==> 5. Run golangci-lint run"
    golangci-lint run
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
} else {
    Write-Host "==> 5. Skip golangci-lint (not installed locally)"
}

$hasGcc = [bool](Get-Command gcc -ErrorAction SilentlyContinue)
Write-Host "==> 6. Run offline tests and coverage (gcc=$hasGcc)"
if ($hasGcc) {
    $env:CGO_ENABLED = "1"
    go test -race -count=1 -shuffle=on "-coverprofile=coverage.out" ./...
} else {
    $env:CGO_ENABLED = "0"
    Write-Host "    Note: gcc not found, running with -count=1 -shuffle=on (no -race)."
    go test -count=1 -shuffle=on "-coverprofile=coverage.out" ./...
}
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Host "==> 7. Verify coverage thresholds"
$corePkgs = @("github.com/gtl-gh/go-fast-dev/token", "github.com/gtl-gh/go-fast-dev/protection", "github.com/gtl-gh/go-fast-dev/datascope", "github.com/gtl-gh/go-fast-dev/encrypt", "github.com/gtl-gh/go-fast-dev/captcha", "github.com/gtl-gh/go-fast-dev/web")
$funcOut = go tool cover "-func=coverage.out"
$totalLine = $funcOut | Select-Object -Last 1
Write-Host ("    " + $totalLine)
$pkgCov = go test -cover ./...
$failedCov = @()
foreach ($line in $pkgCov) {
    if ($line -match '^ok\s+(\S+)\s+.*coverage:\s+([\d.]+)%') {
        $pkg = $Matches[1]
        $pct = [double]$Matches[2]
        if ($corePkgs -contains $pkg) {
            Write-Host ("    [CORE] {0} => {1}%" -f $pkg, $pct)
            if ($pct -lt 85.0) {
                $failedCov += ("{0} ({1}% < 85%)" -f $pkg, $pct)
            }
        }
    }
}
if ($failedCov.Count -gt 0) {
    Write-Host ("    [WARN] Core packages below 85%: " + ($failedCov -join ", "))
}

Write-Host "==> 8. Cross-platform CGO_ENABLED=0 builds"
$env:CGO_ENABLED = "0"
$env:GOOS = "linux"
go build ./...
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
$env:GOOS = "windows"
go build ./...
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Host "All local gates passed!"
