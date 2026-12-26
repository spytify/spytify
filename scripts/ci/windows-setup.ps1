# CI only: installs Spytify with its setup file on a Windows runner, checks
# what it leaves, and uninstalls it. In between, windows-route.ps1 tries the
# installed programs with the test player, through VB-CABLE.
param([Parameter(Mandatory)][string]$Setup, [Parameter(Mandatory)][string]$Player)
$ErrorActionPreference = "Stop"
$Setup = (Resolve-Path $Setup).Path
$Player = (Resolve-Path $Player).Path
$dir = "$env:ProgramFiles\Spytify"
$key = "HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall\Spytify"
$link = "$env:ProgramData\Microsoft\Windows\Start Menu\Programs\Spytify.lnk"
$render = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\MMDevices\Audio\Render"
$driverName = "{b3f8fa53-0004-438e-9003-51a46e139bfc},6"

function Check([bool]$ok, [string]$what) {
  if (-not $ok) { throw "not so: $what" }
  Write-Host "ok: $what"
}
function Install([string[]]$with) {
  $p = Start-Process $Setup -ArgumentList (@("/S") + @($with | Where-Object { $_ })) -PassThru
  $null = $p.Handle # kept open, or the exit code is lost
  # A prompt nobody answers must not take the whole job.
  if (-not $p.WaitForExit(240000)) { $p.Kill(); throw "the setup file did not end in 4 minutes" }
  $p.ExitCode
}
# The active outputs, as endpoint id and driver name.
function Outputs {
  Get-ChildItem $render | Where-Object { $_.GetValue("DeviceState") -eq 1 } | ForEach-Object {
    [pscustomobject]@{ Id = "{0.0.0.00000000}." + $_.PSChildName; Driver = $_.OpenSubKey("Properties").GetValue($driverName) }
  }
}

function Cable { @(Outputs | Where-Object Driver -eq "VB-Audio Virtual Cable").Count -ge 1 }
# The default devices, as the installed helper saves them.
function Defaults {
  $f = "$env:RUNNER_TEMP\defaults"
  & "$dir\spytify-tap.exe" --save-defaults $f
  if ($LASTEXITCODE -ne 0) { throw "--save-defaults: exit code $LASTEXITCODE" }
  $text = [Text.Encoding]::Unicode.GetString([IO.File]::ReadAllBytes($f))
  # An id every 256 characters (windows/spytify-tap/defaults.h).
  0..5 | ForEach-Object { $text.Substring($_ * 256, 256).Trim([char]0) }
}

& "$PSScriptRoot\windows-shots.ps1" -Exe $Setup -Out shots -Pages install-1-components, install-2-folder
# This runner has neither ffmpeg nor a graphics driver: both go in.
Check ((Install "/CABLE=0") -eq 0) "it installs without VB-CABLE"
Check (-not (Cable)) "no VB-CABLE yet"
foreach ($f in "Spytify.exe", "spytifyd.exe", "spytify-cli.exe", "spytify-tap.exe", "ffmpeg.exe", "opengl\opengl32.dll", "uninstall.exe") {
  Check (Test-Path "$dir\$f") "$f is there"
}
Check (Test-Path $link) "the Start menu has it"
Check ((Get-ItemProperty $key).UninstallString -eq "`"$dir\uninstall.exe`"") "Windows lists it"
& "$dir\spytifyd.exe" -version
Check ($LASTEXITCODE -eq 0) "the installed recorder starts"

Copy-Item "$dir\ffmpeg.exe" (New-Item -ItemType Directory -Force "$env:RUNNER_TEMP\own ffmpeg").FullName

# A running program is not replaced, nor ended.
$env:SPYTIFY_CONFIG = "$env:RUNNER_TEMP\setup\config.toml"
$env:SPYTIFY_SOCKET = "$env:RUNNER_TEMP\setup.sock"
$recorder = Start-Process "$dir\spytifyd.exe" -PassThru
Start-Sleep -Seconds 3
Check (-not $recorder.HasExited) "the recorder runs"
Check ((Install "/CABLE=0") -eq 1) "the setup file refuses while it runs"
Check (-not $recorder.HasExited) "the recorder still runs"
$recorder.Kill(); $recorder.WaitForExit()

# VB-Audio signed every file Windows loads or runs, and trusting that signer
# keeps Windows from asking on this runner, which nobody watches and which is
# thrown away. The setup file never does this: on a user's computer, Windows
# asks.
$signed = Get-ChildItem "$dir\vbcable" -Include *.exe, *.cat, *.sys -Recurse | ForEach-Object { Get-AuthenticodeSignature $_.FullName }
$signed | Format-Table @{ n = "File"; e = { Split-Path $_.Path -Leaf } }, Status, @{ n = "Signer"; e = { $_.SignerCertificate.Subject } } -AutoSize | Out-String -Width 250 | Write-Host
$store = [System.Security.Cryptography.X509Certificates.X509Store]::new("TrustedPublisher", "LocalMachine")
$store.Open("ReadWrite")
$signed | Where-Object SignerCertificate | ForEach-Object { $store.Add($_.SignerCertificate) }
$store.Close()
$before = @(Defaults)
Check ((Install) -eq 0) "it installs over itself, with VB-CABLE"
Check (Cable) "Windows has VB-CABLE's output"
$after = @(Defaults)
0..5 | ForEach-Object { Write-Host "default $_`: '$($before[$_])' then '$($after[$_])'" }
# The runner has no microphone, so the cable's is the only one.
Check (-not (0..5 | Where-Object { $before[$_] -and $before[$_] -ne $after[$_] })) "the default sound devices are still the user's"

# The app updating itself: the setup file waits for it to close, then opens it
# again, and leaves VB-CABLE as it is.
$recorder = Start-Process "$dir\spytifyd.exe" -PassThru
Start-Sleep -Seconds 3
$u = Start-Process $Setup -ArgumentList "/S", "/UPDATE=1" -PassThru
$null = $u.Handle
Start-Sleep -Seconds 5
Check (-not $u.HasExited) "an update waits for the recorder to close"
$recorder.Kill(); $recorder.WaitForExit()
Check ($u.WaitForExit(120000) -and $u.ExitCode -eq 0) "it then installs"
for ($i = 0; $i -lt 20 -and -not (Get-Process Spytify -ErrorAction SilentlyContinue); $i++) { Start-Sleep -Seconds 1 }
Check ([bool](Get-Process Spytify -ErrorAction SilentlyContinue)) "it opens the new version"
Get-Process Spytify, spytifyd -ErrorAction SilentlyContinue | Stop-Process -Force
Start-Sleep -Seconds 2
Check (Cable) "VB-CABLE is still there"

& "$PSScriptRoot\windows-route.ps1" -Folder $dir -Player $Player -Timelines testdata/timelines

# The folder may hold a file of the user's, which stays, as do the settings
# unless their box is ticked.
Set-Content "$dir\mine.txt" "mine"
$settings = "$env:APPDATA\spytify"
New-Item -ItemType Directory -Force $settings | Out-Null
Set-Content "$settings\config.toml" ""
function Uninstall([string[]]$with) {
  Start-Process "$dir\uninstall.exe" -ArgumentList (@("/S") + @($with | Where-Object { $_ })) -Wait
  # It goes on from a copy of itself.
  for ($i = 0; $i -lt 60 -and (Get-Process | Where-Object { $_.Path -like "$env:TEMP\*nsu*" -or $_.Name -like "Un_*" -or $_.Name -like "VBCABLE*" }); $i++) { Start-Sleep -Seconds 1 }
}
# _?= keeps it from going on as a copy of itself.
& "$PSScriptRoot\windows-shots.ps1" -Exe "$dir\uninstall.exe" -With "_?=$dir" -Out shots -Pages uninstall-1-confirm, uninstall-2-components
Uninstall
Check (-not (Test-Path $key)) "Windows no longer lists it"
Check (-not (Test-Path $link)) "the Start menu no longer has it"
Check ("$((Get-ChildItem $dir -Recurse).Name)" -eq "mine.txt") "only the user's file is left"
Check (-not (Cable)) "VB-CABLE, which came with it, is gone"
Check (Test-Path $settings) "the settings are kept"

Check ((Install "/CABLE=0") -eq 0) "it installs again"
Uninstall "/SETTINGS=1"
Check (-not (Test-Path $settings)) "the settings are gone when asked"

# With an ffmpeg of the computer's own, far along a PATH longer than NSIS's
# strings, Spytify's stays out.
$env:Path = ("C:\nothing here;" * 200) + $env:Path + ";$env:RUNNER_TEMP\own ffmpeg"
& "$PSScriptRoot\windows-shots.ps1" -Exe $Setup -Out shots -Pages install-with-own-ffmpeg
Check ((Install "/CABLE=0") -eq 0) "it installs beside the computer's ffmpeg"
Check (-not (Test-Path "$dir\ffmpeg*")) "Spytify's ffmpeg is left out"
Check (Test-Path "$dir\opengl\opengl32.dll") "OpenGL, still missing, is there"
Uninstall
Check (-not (Test-Path "$dir\Spytify.exe")) "it uninstalls without its ffmpeg"
