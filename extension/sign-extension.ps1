# Sign the VideoStorageAI Companion Bridge for permanent Firefox install
#
# Usage:
#   .\sign-extension.ps1
#
# Requires WEB_EXT_API_KEY and WEB_EXT_API_SECRET in the environment.
# Get them from https://addons.mozilla.org/developers/addon/api/key/
#
# The signed .xpi is written to extension\web-ext-artifacts\ and can be
# installed permanently in Firefox (temporary add-ons vanish on restart).

$ErrorActionPreference = 'Stop'
$extDir = $PSScriptRoot

Write-Host "=== VideoStorageAI Companion Bridge - AMO signing ===" -ForegroundColor Cyan

# --- 1. Check credentials -------------------------------------------------
if (-not $env:WEB_EXT_API_KEY -or -not $env:WEB_EXT_API_SECRET) {
	Write-Host ""
	Write-Host "MISSING CREDENTIALS" -ForegroundColor Yellow
	Write-Host ""
	Write-Host "1. Open https://addons.mozilla.org/developers/addon/api/key/"
	Write-Host "2. Sign in with your Mozilla account"
	Write-Host "3. Click 'Generate new credentials'"
	Write-Host "4. Copy the JWT issuer and JWT secret, then run:"
	Write-Host ""
	Write-Host '   $env:WEB_EXT_API_KEY    = "user:12345678:123"' -ForegroundColor Green
	Write-Host '   $env:WEB_EXT_API_SECRET = "your-secret-here"' -ForegroundColor Green
	Write-Host '   .\sign-extension.ps1' -ForegroundColor Green
	Write-Host ""
	Write-Host "Credentials are read from the environment only - never written to disk."
	exit 1
}

Write-Host ("API key: " + $env:WEB_EXT_API_KEY.Substring(0, [Math]::Min(12, $env:WEB_EXT_API_KEY.Length)) + "...") -ForegroundColor DarkGray

# --- 1b. Clock sanity check ----------------------------------------------
# AMO rejects JWTs whose iat is more than ~60s off. A skewed clock produces an
# "Unauthorized / JWT iat is invalid" error that looks like a bad API key, so
# check BEFORE uploading rather than debugging the wrong thing afterwards.
Write-Host ""
Write-Host "--- Clock check ---" -ForegroundColor Cyan
try {
	$resp = Invoke-WebRequest -Uri "https://www.google.com" -Method Head -TimeoutSec 15 -UseBasicParsing
	$serverUTC = [datetime]::Parse($resp.Headers['Date']).ToUniversalTime()
	$localUTC = (Get-Date).ToUniversalTime()
	$drift = [math]::Round(($localUTC - $serverUTC).TotalSeconds, 1)
	Write-Host ("Local UTC:  " + $localUTC.ToString("yyyy-MM-dd HH:mm:ss"))
	Write-Host ("Server UTC: " + $serverUTC.ToString("yyyy-MM-dd HH:mm:ss"))
	Write-Host ("Drift:      " + $drift + "s")
	if ([math]::Abs($drift) -gt 60) {
		Write-Host ""
		Write-Host "CLOCK IS OUT OF SYNC - AMO will reject the signing request." -ForegroundColor Red
		Write-Host "Fix it (elevated PowerShell), then re-run:" -ForegroundColor Yellow
		Write-Host "  Set-Service w32time -StartupType Automatic"
		Write-Host "  Start-Service w32time"
		Write-Host '  w32tm /config /manualpeerlist:"time.windows.com,0x9" /syncfromflags:manual /update'
		Write-Host "  Restart-Service w32time"
		Write-Host "  w32tm /resync /force"
		exit 1
	}
	Write-Host "Clock OK." -ForegroundColor Green
}
catch {
	Write-Host ("Could not verify clock (" + $_.Exception.Message + ") - continuing anyway.") -ForegroundColor Yellow
}

# --- 2. Lint (must be clean) ---------------------------------------------
Write-Host ""
Write-Host "--- Linting ---" -ForegroundColor Cyan
Push-Location $extDir
try {
	npx --yes web-ext lint --output text 2>&1 | Select-Object -Last 6
	if ($LASTEXITCODE -ne 0) {
		Write-Host "Lint failed - fix errors before signing." -ForegroundColor Red
		exit 1
	}

	# --- 3. Build ---------------------------------------------------------
	Write-Host ""
	Write-Host "--- Building ---" -ForegroundColor Cyan
	npx --yes web-ext build --config .web-ext-config.cjs --ignore-files "sign-extension.ps1" ".web-ext-config.cjs" --overwrite-dest 2>&1 | Select-Object -Last 3
	if ($LASTEXITCODE -ne 0) {
		Write-Host "Build failed." -ForegroundColor Red
		exit 1
	}

	# --- 4. Sign ----------------------------------------------------------
	Write-Host ""
	Write-Host "--- Signing (unlisted channel) ---" -ForegroundColor Cyan
	Write-Host "This uploads to AMO for automatic signing. Usually takes 1-3 minutes."
	Write-Host ""

	# Capture output so we can diagnose the specific failure.
	# NOTE: npx writes progress to stderr, and $ErrorActionPreference='Stop' would
	# turn that into a terminating error that kills the script BEFORE the diagnosis
	# below runs. Relax it for this call only.
	$prevEAP = $ErrorActionPreference
	$ErrorActionPreference = 'Continue'
	$signOut = npx --yes web-ext sign --config .web-ext-config.cjs 2>&1 | Out-String
	$signExit = $LASTEXITCODE
	$ErrorActionPreference = $prevEAP
	Write-Host $signOut

	if ($signExit -ne 0) {
		Write-Host ""
		Write-Host "Signing failed." -ForegroundColor Red
		Write-Host ""

		# The most common failure is NOT a bad key - it is a skewed system clock.
		# AMO rejects JWTs whose iat is more than ~60s off, and the error text
		# ("JWT iat is invalid") is easy to misread as an auth problem.
		if ($signOut -match 'JWT iat|issued at time|clock') {
			Write-Host "CAUSE: your system clock is out of sync." -ForegroundColor Yellow
			Write-Host "AMO rejects tokens whose timestamp is more than ~60 seconds off."
			Write-Host ""
			Write-Host "Fix it (run in an elevated PowerShell):" -ForegroundColor Cyan
			Write-Host "  Set-Service w32time -StartupType Automatic"
			Write-Host "  Start-Service w32time"
			Write-Host '  w32tm /config /manualpeerlist:"time.windows.com,0x9" /syncfromflags:manual /update'
			Write-Host "  Restart-Service w32time"
			Write-Host "  w32tm /resync /force"
			Write-Host ""
			Write-Host "Then re-run this script."
		}
		elseif ($signOut -match 'Unauthorized|401') {
			Write-Host "CAUSE: credentials rejected." -ForegroundColor Yellow
			Write-Host "Regenerate at https://addons.mozilla.org/developers/addon/api/key/"
			Write-Host "and make sure WEB_EXT_API_KEY / WEB_EXT_API_SECRET are set in THIS shell."
		}
		elseif ($signOut -match 'already exists|Version .* already') {
			Write-Host "CAUSE: this version is already signed." -ForegroundColor Yellow
			Write-Host "Bump 'version' in manifest.json (e.g. 1.0.0 -> 1.0.1) and re-run."
		}
		elseif ($signOut -match 'ENOTFOUND|ETIMEDOUT|ECONNREFUSED|network') {
			Write-Host "CAUSE: cannot reach addons.mozilla.org." -ForegroundColor Yellow
			Write-Host "Check your VPN/proxy - AMO must be reachable."
		}
		else {
			Write-Host "Unrecognised error - see the output above." -ForegroundColor Yellow
		}
		exit 1
	}

	# --- 5. Report --------------------------------------------------------
	Write-Host ""
	Write-Host "--- Result ---" -ForegroundColor Cyan
	$xpi = Get-ChildItem "web-ext-artifacts" -Filter "*.xpi" -ErrorAction SilentlyContinue |
	Sort-Object LastWriteTime -Descending | Select-Object -First 1
	if ($xpi) {
		Write-Host ("SIGNED: " + $xpi.FullName) -ForegroundColor Green
		Write-Host ("Size:   " + [math]::Round($xpi.Length / 1KB, 1) + " KB")
		Write-Host ("SHA256: " + (Get-FileHash $xpi.FullName -Algorithm SHA256).Hash)
		Write-Host ""
		Write-Host "Install it:" -ForegroundColor Cyan
		Write-Host "  1. Open Firefox -> about:addons"
		Write-Host "  2. Gear icon (top right) -> 'Install Add-on From File...'"
		Write-Host ("  3. Pick: " + $xpi.FullName)
		Write-Host ""
		Write-Host "It now survives Firefox restarts." -ForegroundColor Green
	}
 else {
		Write-Host "No .xpi produced - check the sign output above." -ForegroundColor Yellow
	}
}
finally {
	Pop-Location
}
