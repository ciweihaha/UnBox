# Source-Retest.ps1 — 源管理复测（只读）：进设置页，核对点播源/直播源区块与当前源信息。
# 不导入、不删除、不切换任何源，避免改动用户正在用的配置。
# 经计划任务在 session 1 跑。含中文：下发到 Windows 必须带 UTF-8 BOM。
param(
  [string]$ExePath = 'C:\temp\unbox0917\UnBox-0.9.17-release.exe',
  [string]$OutDir = 'C:\build\unbox-verify-release',
  [string]$UiaPath = ''
)
$ErrorActionPreference = 'Continue'
if (-not $UiaPath) { $UiaPath = Join-Path $PSScriptRoot 'UnBox.Uia.ps1' }
. $UiaPath
if (-not (Test-Path $OutDir)) { New-Item -ItemType Directory -Path $OutDir -Force | Out-Null }
$script:LogFile = Join-Path $OutDir 'source-retest.txt'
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
$gear = Wait-For { Find-Element -Root $script:Win -Name '设置' } -Seconds 10
Log "settings-btn=$($null -ne $gear)"
if ($gear) { Invoke-Element $gear | Out-Null }
Start-Sleep -Seconds 5
# 设置页异步重渲染（CF 目录拉取），等点播源区块出现再 dump。
$vodHead = Wait-For { Find-Element -Root $script:Win -Name '点播源' } -Seconds 20
$liveHead = Find-Element -Root $script:Win -Name '直播源'
Log "vod-section=$($null -ne $vodHead) live-section=$($null -ne $liveHead)"
$all = $script:Win.FindAll($script:TreeScope::Descendants, [System.Windows.Automation.Condition]::TrueCondition)
$hits = @()
foreach ($e in $all) {
  try {
    $n = $e.Current.Name
    if ($n -and ($n -match '点播源|直播源|站点|频道|导入|当前|Cloudflare|聚合|订阅')) { $hits += $n }
  } catch { }
}
$hits = $hits | Sort-Object -Unique
Log "SOURCE-TEXTS count=$($hits.Count)"
foreach ($h in $hits) { Log "  SRC: $h" }
Save-Screenshot -Path (Join-Path $OutDir 'source-settings.jpg') | Out-Null
Stop-UnBoxProcesses
Log 'source-retest done'
