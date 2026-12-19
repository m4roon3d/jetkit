# End-to-end check on a real Windows machine (CI runner):
# starts Jetkit in browser mode, calls every read-only API, then applies one
# harmless per-user tweak and checks that Undo restores the original value.
$ErrorActionPreference = 'Stop'

$urlFile = Join-Path $env:RUNNER_TEMP 'jetkit-url.txt'
Remove-Item $urlFile -ErrorAction SilentlyContinue
$env:JETKIT_BROWSER = '1'; $env:JETKIT_NO_BROWSER = '1'; $env:JETKIT_URL_FILE = $urlFile
$proc = Start-Process -FilePath .\Jetkit.exe -PassThru
try {
  for ($i = 0; $i -lt 50 -and -not (Test-Path $urlFile); $i++) { Start-Sleep -Milliseconds 200 }
  if (-not (Test-Path $urlFile)) { throw 'Jetkit did not start' }
  $url = Get-Content $urlFile -Raw
  $base = ($url -split '/\?')[0]; $tok = ($url -split 't=')[1].Trim()
  function Api($method, $a = @{}) {
    $body = @{ method = $method; args = $a } | ConvertTo-Json -Compress -Depth 5
    $r = Invoke-RestMethod -Uri "$base/api/call" -Method Post -Headers @{ 'X-Token' = $tok } -ContentType 'application/json' -Body $body
    if (-not $r.ok) { throw "$method failed: $($r.error)" }
    return $r.data
  }

  # The token is enforced.
  $denied = $false
  try { Invoke-RestMethod -Uri "$base/api/call" -Method Post -Body '{"method":"info"}' -ContentType 'application/json' | Out-Null } catch { $denied = $true }
  if (-not $denied) { throw 'API answered without a token' }

  $info = Api 'info'; Write-Host "Jetkit $($info.version), admin=$($info.admin)"

  $s = Api 'snapshot'
  Write-Host ("Snapshot: CPU {0:N0}%, memory {1:N1}/{2:N1} GB, {3} processes, {4} findings" -f $s.cpu, ($s.memUsed/1GB), ($s.memTotal/1GB), $s.procCount, $s.findings.Count)
  if ($s.procCount -lt 10) { throw 'Process list looks empty' }
  if ($s.memTotal -le 0) { throw 'No memory info' }
  $s.apps | Select-Object -First 5 | ForEach-Object { Write-Host ("  {0}: {1:N1}% CPU, {2:N0} MB" -f $_.name, $_.cpu, ($_.mem/1MB)) }

  $st = Api 'startup.list'
  Write-Host "Startup: $($st.items.Count) items"
  $st.items | Group-Object kind | ForEach-Object { Write-Host "  $($_.Name): $($_.Count)" }

  $tw = Api 'tweaks.list'
  Write-Host "Tweaks:"; $tw | ForEach-Object { Write-Host ("  [{0}] {1}" -f $(if ($_.on) { 'on ' } else { 'off' }), $_.name) }
  if ($tw.Count -lt 10) { throw 'Tweak list incomplete' }

  $h = Api 'health'
  Write-Host "Health score $($h.score); $($h.checks.Count) checks"; if ($h.error) { Write-Host "  note: $($h.error)" }
  $h.specs | ForEach-Object { Write-Host "  $($_.label): $($_.value)" }

  # Apply + undo a harmless per-user tweak, and check the original value comes back.
  $key = 'HKCU:\Control Panel\Desktop'
  $before = (Get-ItemProperty $key -Name MenuShowDelay -ErrorAction SilentlyContinue).MenuShowDelay
  $r = Api 'tweaks.apply' @{ ids = @('menudelay') }
  if (-not $r[0].ok) { throw "apply failed: $($r[0].error)" }
  $mid = (Get-ItemProperty $key -Name MenuShowDelay).MenuShowDelay
  if ($mid -ne '50') { throw "MenuShowDelay is '$mid' after apply" }
  $r = Api 'tweaks.revert' @{ ids = @('menudelay') }
  if (-not $r[0].ok) { throw "revert failed: $($r[0].error)" }
  $after = (Get-ItemProperty $key -Name MenuShowDelay -ErrorAction SilentlyContinue).MenuShowDelay
  if ($after -ne $before) { throw "Undo restored '$after' instead of '$before'" }
  Write-Host "Apply/undo round trip OK ($before -> $mid -> $after)"

  # Same for a value that didn't exist before: undo must delete it again.
  $k2 = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Explorer\Serialize'
  $existed = $null -ne (Get-ItemProperty $k2 -Name StartupDelayInMSec -ErrorAction SilentlyContinue)
  Api 'tweaks.apply' @{ ids = @('startdelay') } | Out-Null
  Api 'tweaks.revert' @{ ids = @('startdelay') } | Out-Null
  $existsAfter = $null -ne (Get-ItemProperty $k2 -Name StartupDelayInMSec -ErrorAction SilentlyContinue)
  if ($existed -ne $existsAfter) { throw 'Undo did not restore a missing value' }
  Write-Host 'Missing-value undo OK'

  Write-Host 'Smoke test passed.'
} finally {
  Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
}
