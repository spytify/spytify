# CI only: sends the test player (cmd/fakeplayer) to an output and back with
# the capture helper, through the call Windows does not document
# (windows/spytify-tap/route.h). With VB-CABLE installed, it then records it
# with player.protect_output, start to end.
param([Parameter(Mandatory)][string]$Folder, [Parameter(Mandatory)][string]$Player, [Parameter(Mandatory)][string]$Timelines)
$ErrorActionPreference = "Stop"
$Folder = (Resolve-Path $Folder).Path
$Player = (Resolve-Path $Player).Path
$Timelines = (Resolve-Path $Timelines).Path
$tap = "$Folder\spytify-tap.exe"
$render = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\MMDevices\Audio\Render"
$driverName = "{b3f8fa53-0004-438e-9003-51a46e139bfc},6"

function Check([bool]$ok, [string]$what) {
  if (-not $ok) { throw "not so: $what" }
  Write-Host "ok: $what"
}
# The active outputs, as endpoint id and driver name.
function Outputs {
  Get-ChildItem $render | Where-Object { $_.GetValue("DeviceState") -eq 1 } | ForEach-Object {
    [pscustomobject]@{ Id = "{0.0.0.00000000}." + $_.PSChildName; Driver = $_.OpenSubKey("Properties").GetValue($driverName) }
  }
}

$p = Start-Process $Player -ArgumentList "--start-delay", "1s", "--lead-in", "60s", "`"$Timelines\basic.json`"" -PassThru
try {
  Start-Sleep -Seconds 4
  function Route { $r = & $tap --pid $p.Id --get-route; if ($LASTEXITCODE -ne 0) { throw "--get-route: exit code $LASTEXITCODE" }; $r }
  $all = @(Outputs)
  $all | Format-Table | Out-String | Write-Host
  $to = ($all | Sort-Object { $_.Driver -ne "VB-Audio Virtual Cable" } | Select-Object -First 1).Id
  Check ((Route) -contains "plays -") "the player starts on the default output"
  & $tap --pid $p.Id --set-route $to
  Check ($LASTEXITCODE -eq 0) "Windows takes the new output"
  Check ("$(Route)" -match [regex]::Escape("plays $to")) "Windows kept it"
  # The helper records, then loses its reader, as when spytifyd is killed.
  $info = [System.Diagnostics.ProcessStartInfo]::new($tap)
  foreach ($a in "--pid", "$($p.Id)", "--cable", $to, "--back", "-") { $info.ArgumentList.Add($a) }
  $info.RedirectStandardOutput = $true
  $h = [System.Diagnostics.Process]::Start($info)
  $buffer = [byte[]]::new(100000)
  $got = 0
  while ($got -lt $buffer.Length) {
    $n = $h.StandardOutput.BaseStream.Read($buffer, $got, $buffer.Length - $got)
    if ($n -eq 0) { break }
    $got += $n
  }
  Check ($got -eq $buffer.Length) "the helper records from that output"
  Check ([Text.Encoding]::ASCII.GetString($buffer, 0, 11) -eq "SPYTIFY-TAP") "its stream has its header"
  $h.StandardOutput.Close()
  Check ($h.WaitForExit(10000)) "the helper ends once nobody reads it"
  Check ((Route) -contains "plays -") "it gave the player its own output back"
} finally {
  if (-not $p.HasExited) { $p.Kill() }
}

if (-not @(Outputs | Where-Object Driver -eq "VB-Audio Virtual Cable")) {
  Write-Host "no VB-CABLE: nothing recorded through it"
  exit 0
}
# A player that keeps the output it opened, as the test player does, is heard
# there and not a second time; opened again, it plays to the cable, and what
# is recorded there is its sound.
function Hear([string[]]$with, [int]$seconds) {
  $info = [System.Diagnostics.ProcessStartInfo]::new($tap)
  foreach ($a in @("--pid", "$($p.Id)") + $with) { $info.ArgumentList.Add($a) }
  $info.RedirectStandardOutput = $true
  $info.RedirectStandardError = $true
  $h = [System.Diagnostics.Process]::Start($info)
  $said = $h.StandardError.ReadToEndAsync()
  $bytes = [byte[]]::new(48000 * 8 * $seconds)
  $got = 0
  while ($got -lt $bytes.Length) {
    $n = $h.StandardOutput.BaseStream.Read($bytes, $got, $bytes.Length - $got)
    if ($n -eq 0) { break }
    $got += $n
  }
  $h.StandardOutput.Close()
  $null = $h.WaitForExit(10000)
  $first = [Array]::IndexOf($bytes, [byte]10) + 1
  $peak = 0.0
  # The samples are 32-bit floats after the header's line.
  for ($i = $first; $i + 4 -le $got; $i += 64) { $v = [Math]::Abs([BitConverter]::ToSingle($bytes, $i)); if ($v -gt $peak) { $peak = $v } }
  Write-Host $said.Result
  [pscustomobject]@{ Said = $said.Result; Peak = $peak }
}
$play = "--start-delay", "2s", "--lead-in", "1s", "`"$Timelines\basic.json`""
$p = Start-Process $Player -ArgumentList $play -PassThru
try {
  Start-Sleep -Seconds 4
  $cable = "$(@(Route) -match '^cable ')".Substring(6)
  Check ($cable.StartsWith("{")) "the helper finds the cable: $cable"
  & $tap --pid $p.Id --set-route $cable
  $r = Hear @("--cable", $cable) 3
  Check ($r.Said -match "still plays to its own output" -and $r.Said -notmatch "is heard on the default output") "a player that did not move is not heard twice"
  Check ($r.Peak -gt 0.01) "it is recorded all the same"
  $p.Kill(); $p.WaitForExit()
  $p = Start-Process $Player -ArgumentList $play -PassThru
  Start-Sleep -Seconds 4
  $r = Hear @("--cable", $cable, "--back", "-") 5
  Check ($r.Said -match "the mix rate of CABLE Input") "opened again, the player plays to the cable"
  Check ($r.Said -match "is heard on the default output") "it is heard on the default output"
  Check ($r.Peak -gt 0.01) "its sound is recorded there (peak $($r.Peak))"
  Check ((Route) -contains "plays -") "it has its own output back"
} finally {
  if (-not $p.HasExited) { $p.Kill() }
}

# spytifyd itself, killed while it records. Windows' runners list no media
# session, so no track is cut and saved here.
$run = Join-Path $env:RUNNER_TEMP "protected"
New-Item -ItemType Directory -Force $run | Out-Null
$env:SPYTIFY_CONFIG = "$run\config.toml"
$env:SPYTIFY_SOCKET = "$run\s.sock"
$env:SPYTIFY_TARGET_PROCESS = "fakeplayer"
$p = Start-Process $Player -ArgumentList "--start-delay", "8s", "--lead-in", "60s", "`"$Timelines\basic.json`"" -PassThru
$log = "$run\spytifyd.log"
try {
  $r = Start-Process "$Folder\spytifyd.exe" -PassThru -NoNewWindow -RedirectStandardError $log -RedirectStandardOutput "$run\out.log" -ArgumentList `
    "--once", "--idle-exit", "0", "--wait-target", "20s", "--set", "output.dir=$run\out", "--set", "player.protect_output=true"
  Start-Sleep -Seconds 15
  Check (-not $r.HasExited) "the recorder records"
  Check (-not ((Route) -contains "plays -")) "the player is sent to the cable"
  Check ([bool](Select-String -Path $log -SimpleMatch "plays to the virtual cable" -Quiet)) "the log says so"
  $r.Kill(); $r.WaitForExit()
  for ($i = 0; $i -lt 10 -and -not ((Route) -contains "plays -"); $i++) { Start-Sleep -Seconds 1 }
  Check ((Route) -contains "plays -") "the recorder killed, the player has its own output back"
} finally {
  Get-Content $log -ErrorAction SilentlyContinue
  if (-not $p.HasExited) { $p.Kill() }
}
