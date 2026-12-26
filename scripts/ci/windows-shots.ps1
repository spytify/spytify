# CI only: saves pictures of the setup file's pages, or the uninstaller's,
# for the pull request, and installs or removes nothing: it closes them
# before their last button.
param([Parameter(Mandatory)][string]$Exe, [string]$With, [Parameter(Mandatory)][string]$Out, [Parameter(Mandatory)][string[]]$Pages)
$ErrorActionPreference = "Stop"
Add-Type -AssemblyName System.Drawing
Add-Type -Namespace Shots -Name Win -MemberDefinition @"
[StructLayout(LayoutKind.Sequential)] public struct Rect { public int L, T, R, B; }
[DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr w, out Rect r);
[DllImport("user32.dll")] public static extern bool PrintWindow(IntPtr w, IntPtr dc, uint flags);
[DllImport("user32.dll")] public static extern bool PostMessage(IntPtr w, uint m, IntPtr wp, IntPtr lp);
"@
New-Item -ItemType Directory -Force $Out | Out-Null
$start = @{ FilePath = $Exe; PassThru = $true }
if ($With) { $start.ArgumentList = $With }
$p = Start-Process @start
try {
  for ($i = 0; $i -lt 60 -and $p.MainWindowHandle -eq 0; $i++) { Start-Sleep -Milliseconds 500; $p.Refresh() }
  if ($p.MainWindowHandle -eq 0) { throw "$Exe shows no window" }
  $w = $p.MainWindowHandle
  foreach ($page in $Pages) {
    Start-Sleep -Seconds 2
    $r = New-Object Shots.Win+Rect
    $null = [Shots.Win]::GetWindowRect($w, [ref]$r)
    $image = New-Object System.Drawing.Bitmap ($r.R - $r.L), ($r.B - $r.T)
    $g = [System.Drawing.Graphics]::FromImage($image)
    $dc = $g.GetHdc()
    # 2 is PW_RENDERFULLCONTENT.
    $null = [Shots.Win]::PrintWindow($w, $dc, 2)
    $g.ReleaseHdc($dc)
    $image.Save((Join-Path (Resolve-Path $Out).Path "$page.png"))
    Write-Host "saved $page"
    # WM_COMMAND for button 1, Next.
    if ($page -ne $Pages[-1]) { $null = [Shots.Win]::PostMessage($w, 0x111, [IntPtr]1, [IntPtr]::Zero) }
  }
} finally {
  if (-not $p.HasExited) { $p.Kill(); $p.WaitForExit() }
}
