# Live-Retest.ps1 — 直播 CCTV综合 / CCTV体育 复测（慢网络，长等待），先 dump 频道行名。
# 经计划任务在 session 1 跑。含中文：下发到 Windows 必须带 UTF-8 BOM。
# 频道行名是「CCTV综合」「CCTV体育」（不是 CCTV-1/CCTV-5，第 25 轮实测）；旧名只作兜底。
param(
  [string]$ExePath = 'C:\temp\unbox0917\UnBox-0.9.17-release.exe',
  [string]$OutDir = 'C:\build\unbox-verify-release',
  [string]$UiaPath = ''
)
$ErrorActionPreference = 'Continue'
if (-not $UiaPath) { $UiaPath = Join-Path $PSScriptRoot 'UnBox.Uia.ps1' }
. $UiaPath
if (-not (Test-Path $OutDir)) { New-Item -ItemType Directory -Path $OutDir -Force | Out-Null }
$script:LogFile = Join-Path $OutDir 'live-retest.txt'
Remove-Item $script:LogFile -ErrorAction SilentlyContinue
function Log { param([string]$s) Add-Content -Path $script:LogFile -Value ("$(Get-Date -Format 'HH:mm:ss') $s") -Encoding UTF8; Write-Output $s }
function Wait-For {
  param([scriptblock]$Cond, [int]$Seconds = 15, [int]$StepMs = 500)
  $end = (Get-Date).AddSeconds($Seconds)
  while ((Get-Date) -lt $end) {
    try { $r = & $Cond; if ($r) { return $r } } catch { }
    Start-Sleep -Milliseconds $StepMs
  }
  return $null
}
function Click-Name {
  param([string]$Name, [int]$WaitSeconds = 10)
  $el = Wait-For { Find-Element -Root $script:Win -Name $Name } -Seconds $WaitSeconds
  if (-not $el) { return $false }
  $ok = Invoke-Element $el
  if (-not $ok) {
    try { $r = $el.Current.BoundingRectangle; Click-At -X ([int]($r.X + $r.Width / 2)) -Y ([int]($r.Y + $r.Height / 2)); $ok = $true } catch { }
  }
  return $ok
}
function Get-TimeTexts {
  $all = $script:Win.FindAll($script:TreeScope::Descendants, [System.Windows.Automation.Condition]::TrueCondition)
  $secs = @()
  foreach ($e in $all) {
    try {
      $n = $e.Current.Name
      # 进度文本是「mm:ss / mm:ss」合一名，取斜杠前当前进度（第 26 轮实测）。
      if ($n -and ($n -match '^\s*(\d{1,2}):(\d{2})(?::(\d{2}))?\s*(/|$)')) {
        $m = [regex]::Match($n, '(\d{1,2}):(\d{2})(?::(\d{2}))?')
        if ($m.Groups[3].Success) { $secs += ([int]$m.Groups[1].Value * 3600 + [int]$m.Groups[2].Value * 60 + [int]$m.Groups[3].Value) }
        else { $secs += ([int]$m.Groups[1].Value * 60 + [int]$m.Groups[2].Value) }
      }
    } catch { }
  }
  return $secs
}
function Dump-ChannelNames {
  $all = $script:Win.FindAll($script:TreeScope::Descendants, [System.Windows.Automation.Condition]::TrueCondition)
  $names = @()
  foreach ($e in $all) {
    try {
      $n = $e.Current.Name; $t = $e.Current.ControlType.ProgrammaticName
      if ($n -and ($n -match 'CCTV|卫视|凤凰|BBC|香港|澳门|CGTN')) { $names += "[$t] $n" }
    } catch { }
  }
  $names = $names | Sort-Object -Unique
  Log "CHANNELS count=$($names.Count)"
  foreach ($n in $names) { Log "  CH: $n" }
  return $names
}
function Dump-PlayStatus {
  param([string]$Tag)
  $all = $script:Win.FindAll($script:TreeScope::Descendants, [System.Windows.Automation.Condition]::TrueCondition)
  $hits = @()
  foreach ($e in $all) {
    try {
      $n = $e.Current.Name
      if ($n -and ($n -match '播放|失败|重连|缓冲|暂停|当前频道|无法|错误')) {
        $r = $e.Current.BoundingRectangle
        $hits += "$n [$($e.Current.ControlType.ProgrammaticName) class=$($e.Current.ClassName) rect=$([int]$r.Width)x$([int]$r.Height)@$([int]$r.X),$([int]$r.Y) offscreen=$($e.Current.IsOffscreen)]"
      }
    } catch { }
  }
  $hits = $hits | Sort-Object -Unique
  Log "STATUS[$Tag] count=$($hits.Count)"
  foreach ($h in $hits) { Log "  ST: $h" }
  return $hits
}

Stop-UnBoxProcesses
$proc = Start-Process -FilePath $ExePath -WorkingDirectory (Split-Path $ExePath -Parent) -PassThru
$script:AppPid = $proc.Id
$script:Win = $null
for ($i = 0; $i -lt 30; $i++) {
  Start-Sleep -Seconds 2
  $script:Win = Get-UnBoxWindowForPid -ProcessId $script:AppPid
  if ($null -ne $script:Win) { break }
}
Log "win=$($null -ne $script:Win) pid=$($script:AppPid)"
Set-ActiveWindow -Window $script:Win
Click-Name '直播' | Out-Null
Start-Sleep -Seconds 5
Dump-ChannelNames
# CCTV-1
$row1 = $null
foreach ($pat in @('*CCTV综合*', '*CCTV-1*', '*CCTV1*')) {
  $row1 = Find-ChannelRow -Root $script:Win -NameLike $pat
  if ($row1) { Log "cctv1-row matched pattern '$pat'"; break }
}
Log "cctv1-row=$($null -ne $row1)"
if ($row1) {
  Invoke-Element $row1 | Out-Null
  Start-Sleep -Seconds 20
  $t1 = Get-TimeTexts
  Start-Sleep -Seconds 8
  $t2 = Get-TimeTexts
  Log "CCTV-1 progress t1='$($t1 -join ',')' t2='$($t2 -join ',')'"
  Dump-PlayStatus -Tag 'cctv1'
  Save-Screenshot -Path (Join-Path $OutDir 'live-cctv1.jpg') | Out-Null
}
# CCTV-5: try name variants
$row5 = $null
foreach ($pat in @('*CCTV体育*', '*CCTV-5*', '*CCTV5*')) {
  $row5 = Find-ChannelRow -Root $script:Win -NameLike $pat
  if ($row5) { Log "cctv5-row matched pattern '$pat'"; break }
}
Log "cctv5-row=$($null -ne $row5)"
if ($row5) {
  Invoke-Element $row5 | Out-Null
  Start-Sleep -Seconds 20
  $t5a = Get-TimeTexts
  Start-Sleep -Seconds 8
  $t5b = Get-TimeTexts
  Log "CCTV-5 progress t1='$($t5a -join ',')' t2='$($t5b -join ',')'"
  Dump-PlayStatus -Tag 'cctv5'
  Save-Screenshot -Path (Join-Path $OutDir 'live-cctv5.jpg') | Out-Null
}
Stop-UnBoxProcesses
Log 'live-retest done'
