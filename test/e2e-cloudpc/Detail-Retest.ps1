# Detail-Retest.ps1 — 详情页 + 点播播放复测（慢网络，长等待）。
# 经计划任务在 session 1 跑。含中文：下发到 Windows 必须带 UTF-8 BOM，否则 PowerShell 5.1 按 ANSI 解析。
# 点卡片按面积最大候选（海报卡片）选，跳过同名的历史搜索小按钮（chip）——
# 集数名是「第01集」带前导零，找第 1 集的正则要容忍 0*（第 26 轮实测）。
# 按名字精确找会先命中 chip，点了只会重跑搜索、进不了详情（第 25 轮实测）。
param(
  [string]$ExePath = 'C:\temp\unbox0917\UnBox-0.9.17-release.exe',
  [string]$OutDir = 'C:\build\unbox-verify-release',
  [string]$UiaPath = ''
)
$ErrorActionPreference = 'Continue'
if (-not $UiaPath) { $UiaPath = Join-Path $PSScriptRoot 'UnBox.Uia.ps1' }
. $UiaPath
if (-not (Test-Path $OutDir)) { New-Item -ItemType Directory -Path $OutDir -Force | Out-Null }
$script:LogFile = Join-Path $OutDir 'detail-retest.txt'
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
function Click-AtCenter {
  param($el)
  try {
    $r = $el.Current.BoundingRectangle
    Click-At -X ([int]($r.X + $r.Width / 2)) -Y ([int]($r.Y + $r.Height / 2))
    return $true
  } catch { return $false }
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
function Dump-AllTexts {
  param([string]$Tag, [int]$Max = 120)
  $all = $script:Win.FindAll($script:TreeScope::Descendants, [System.Windows.Automation.Condition]::TrueCondition)
  $names = @()
  foreach ($e in $all) {
    try { $n = $e.Current.Name; if ($n) { $names += $n } } catch { }
  }
  $names = $names | Sort-Object -Unique
  Log "DUMP[$Tag] uniqueTexts=$($names.Count)"
  foreach ($n in ($names | Select-Object -First $Max)) { Log "  TXT: $n" }
  return $names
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
Log "win=$($null -ne $script:Win) pid=$($script:AppPid) title='$($script:Win.Current.Name)'"
Set-ActiveWindow -Window $script:Win
Click-Name '搜索' | Out-Null
Start-Sleep -Seconds 1
$box = $null
$all = $script:Win.FindAll($script:TreeScope::Descendants, [System.Windows.Automation.Condition]::TrueCondition)
foreach ($e in $all) {
  try { if ($e.Current.ControlType.ProgrammaticName -eq 'ControlType.Edit') { $box = $e; break } } catch { }
}
if (-not $box) { Log 'no-search-box'; Stop-UnBoxProcesses; exit 1 }
Set-InputText -Edit $box -Text '小城良方' | Out-Null
Send-Key '{ENTER}'
$found = Wait-For { (Find-Elements -Root $script:Win -NameLike '*小城良方*').Count -ge 2 } -Seconds 45
Log "search-found=$($null -ne $found)"
$c1 = (Find-Elements -Root $script:Win -NameLike '*小城良方*').Count
Start-Sleep -Seconds 8
$c2 = (Find-Elements -Root $script:Win -NameLike '*小城良方*').Count
Log "result-count c1=$c1 c2=$c2 (after 8s settle)"
Save-Screenshot -Path (Join-Path $OutDir 'detail-search.jpg') | Out-Null
# 候选里挑面积最大的（海报卡片）；高 <40 的小按钮是历史搜索 chip，跳过。
$card = $null; $bestArea = -1
foreach ($c in (Find-Elements -Root $script:Win -NameLike '*小城良方*')) {
  try {
    $r = $c.Current.BoundingRectangle
    Log "cand name='$($c.Current.Name)' type=$($c.Current.ControlType.ProgrammaticName) rect=$([int]$r.Width)x$([int]$r.Height)"
    if ($c.Current.ControlType.ProgrammaticName -eq 'ControlType.Button' -and $r.Height -lt 40) { continue }
    $area = $r.Width * $r.Height
    if ($area -gt $bestArea) { $bestArea = $area; $card = $c }
  } catch { continue }
}
if ($card) {
  try { Log "card-name='$($card.Current.Name)'" } catch { }
  $ok = Click-AtCenter $card
  Log "mouse-click-card=$ok"
  Start-Sleep -Seconds 15
  $all2 = $script:Win.FindAll($script:TreeScope::Descendants, [System.Windows.Automation.Condition]::TrueCondition)
  $epTexts = @(); $lineTexts = @(); $simTexts = @()
  foreach ($e in $all2) {
    try {
      $n = $e.Current.Name
      if ($n -and ($n -match '第\s*\d+\s*集')) { $epTexts += $n }
      if ($n -and ($n -match '线路')) { $lineTexts += $n }
      if ($n -and ($n -match '类似|相关推荐|选集')) { $simTexts += $n }
    } catch { }
  }
  Log "detail: episodeTexts=$($epTexts.Count) first='$($epTexts | Select-Object -First 3)' lineTexts=$($lineTexts.Count) lines='$($lineTexts -join ',')' sim='$($simTexts -join ',')'"
  Dump-AllTexts -Tag 'detail' -Max 100
  Save-Screenshot -Path (Join-Path $OutDir 'detail-page.jpg') | Out-Null
  $ep1 = $null
  foreach ($e in $all2) {
    try { if ($e.Current.Name -match '第\s*0*1\s*集') { $ep1 = $e; break } } catch { }
  }
  if ($ep1) {
    $ok2 = Click-AtCenter $ep1
    Log "click-ep1=$ok2"
    Start-Sleep -Seconds 15
    $t1 = Get-TimeTexts
    Start-Sleep -Seconds 8
    $t2 = Get-TimeTexts
    Log "VOD progress t1='$($t1 -join ',')' t2='$($t2 -join ',')'"
    Send-Key ' '
    Start-Sleep -Seconds 3
    $tp1 = Get-TimeTexts
    Start-Sleep -Seconds 5
    $tp2 = Get-TimeTexts
    Log "VOD pause tp1='$($tp1 -join ',')' tp2='$($tp2 -join ',')'"
    Send-Key ' '
    Start-Sleep -Seconds 3
    $tr1 = Get-TimeTexts
    Start-Sleep -Seconds 8
    $tr2 = Get-TimeTexts
    Log "VOD resume tr1='$($tr1 -join ',')' tr2='$($tr2 -join ',')'"
    Save-Screenshot -Path (Join-Path $OutDir 'vod-playing.jpg') | Out-Null
  } else {
    Log 'no-episode-1-to-click'
  }
} else {
  Log 'no-card-found'
}
Stop-UnBoxProcesses
Log 'detail-retest done'
