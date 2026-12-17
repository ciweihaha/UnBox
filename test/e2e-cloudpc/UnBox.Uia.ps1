# UnBox.Uia.ps1 — UnBox 云电脑端到端测试的 UIA 助手。
#
# 用法：. .\UnBox.Uia.ps1
# 在云电脑 session 1（交互会话）里跑：WinRM session 0 看不到桌面，
# 所以测试脚本要经计划任务（LogonType Interactive）在 session 1 里执行。
# 中文元素名在脚本内直接用原文匹配；WinRM 回显会变 ??，不要靠回显读中文，
# 一律把结果写进报告文件再拉回来看。
# 鼠标合成输入在该 app 里不可靠：点按一律用 UIA InvokePattern；
# 滚轮测试必须先把光标移到列表上方再滚（0.9.16 的教训）。

Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes
Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing

Add-Type @"
using System;
using System.Runtime.InteropServices;
public static class NativeInput {
  [DllImport("user32.dll")] public static extern bool SetCursorPos(int X, int Y);
  [DllImport("user32.dll")] public static extern void mouse_event(uint dwFlags, uint dx, uint dy, int dwData, UIntPtr dwExtraInfo);
  public const uint MOUSEEVENTF_WHEEL = 0x0800;
  [DllImport("user32.dll")] public static extern uint GetWindowThreadProcessId(IntPtr hWnd, out uint lpdwProcessId);
  [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr hWnd);
  [DllImport("user32.dll")] public static extern bool ShowWindow(IntPtr hWnd, int nCmdShow);
  [DllImport("kernel32.dll")] public static extern IntPtr GetConsoleWindow();
}
"@

$script:AE = [System.Windows.Automation.AutomationElement]
$script:TreeScope = [System.Windows.Automation.TreeScope]
$script:NameProp = [System.Windows.Automation.AutomationElement]::NameProperty
$script:InvokePattern = [System.Windows.Automation.InvokePattern]::Pattern
$script:ValuePattern = [System.Windows.Automation.ValuePattern]::Pattern
$script:RangePattern = [System.Windows.Automation.RangeValuePattern]::Pattern
$script:ScrollPattern = [System.Windows.Automation.ScrollPattern]::Pattern

# 主窗口标题带版本号（P01，57b2472 起：UnBox 0.9.18 / UnBox 0.9.17-test），
# UIA Name 就是标题。按名字精确匹配 'UnBox' 永远找不到窗口——2026-12-16
# 0.9.18 云电脑复测三项全 FAIL 的根因就是这个（窗口 5 秒内正常出现，
# 截图里 UI 已渲染，是脚本认不出）。一律按前缀 'UnBox' 枚举顶层窗口。
function Get-UnBoxWindows {
  $all = $script:AE::RootElement.FindAll($script:TreeScope::Children,
    [System.Windows.Automation.Condition]::TrueCondition)
  $out = @()
  foreach ($w in $all) {
    try { if ($w.Current.Name -like 'UnBox*') { $out += $w } } catch { }
  }
  return $out
}

function Get-UnBoxWindow {
  $wins = Get-UnBoxWindows
  if ($wins.Count -gt 0) { return $wins[0] }
  return $null
}

function Get-WindowOwnerPid {
  param([IntPtr]$Handle)
  $pidOut = 0
  [void][NativeInput]::GetWindowThreadProcessId($Handle, [ref]$pidOut)
  return $pidOut
}

# Get-UnBoxWindowForPid 只认属于指定进程的 UnBox 窗口：云电脑上可能残留
# 旧版进程（0.9.16 轮的 UB916-Launch 就留了一个），按名字找会测到旧窗口。
function Get-UnBoxWindowForPid {
  param([int]$ProcessId)
  foreach ($w in (Get-UnBoxWindows)) {
    try {
      $h = $w.Current.NativeWindowHandle
      if ($h -and (Get-WindowOwnerPid -Handle ([IntPtr]$h)) -eq $ProcessId) { return $w }
    } catch { }
  }
  return $null
}

function Stop-UnBoxProcesses {
  Get-Process | Where-Object { $_.Name -like 'UnBox*' } | ForEach-Object {
    try { Stop-Process -Id $_.Id -Force -ErrorAction SilentlyContinue } catch { }
  }
  Start-Sleep -Seconds 2
}

function Find-Element {
  param(
    [System.Windows.Automation.AutomationElement]$Root,
    [string]$Name,
    [switch]$Exact
  )
  if (-not $Root) { return $null }
  $cond = New-Object System.Windows.Automation.PropertyCondition($script:NameProp, $Name)
  $el = $Root.FindFirst($script:TreeScope::Descendants, $cond)
  if ($el -or $Exact) { return $el }
  # 模糊匹配：名字包含给定文本的第一个元素。
  $all = $Root.FindAll($script:TreeScope::Descendants, [System.Windows.Automation.Condition]::TrueCondition)
  foreach ($e in $all) {
    try { if ($e.Current.Name -like "*$Name*") { return $e } } catch { }
  }
  return $null
}

function Find-Elements {
  param(
    [System.Windows.Automation.AutomationElement]$Root,
    [string]$NameLike
  )
  if (-not $Root) { return @() }
  $out = @()
  $all = $Root.FindAll($script:TreeScope::Descendants, [System.Windows.Automation.Condition]::TrueCondition)
  foreach ($e in $all) {
    try { if ($e.Current.Name -like $NameLike) { $out += $e } } catch { }
  }
  return $out
}

function Get-ElementRect {
  param([System.Windows.Automation.AutomationElement]$El)
  if (-not $El) { return $null }
  try { return $El.Current.BoundingRectangle } catch { return $null }
}

function Invoke-Element {
  param([System.Windows.Automation.AutomationElement]$El)
  if (-not $El) { return $false }
  try {
    $p = $El.GetCurrentPattern($script:InvokePattern)
    $p.Invoke()
    return $true
  } catch { return $false }
}

function Invoke-ElementOrAncestor {
  param([System.Windows.Automation.AutomationElement]$El)
  if (-not $El) { return $false }
  $cur = $El
  for ($i = 0; $i -lt 4 -and $cur; $i++) {
    if (Invoke-Element $cur) { return $true }
    try { $cur = [System.Windows.Automation.TreeWalker]::RawViewWalker.GetParent($cur) } catch { $cur = $null }
  }
  return $false
}

# Find-ChannelRow 找直播频道行：必须拿 ListItem 本身。行里的台名文本
# （ControlType.Text）和行同名，Find-Element 会先撞到文本，点它没用。
function Find-ChannelRow {
  param(
    [System.Windows.Automation.AutomationElement]$Root,
    [string]$NameLike
  )
  if (-not $Root) { return $null }
  $all = $Root.FindAll($script:TreeScope::Descendants, [System.Windows.Automation.Condition]::TrueCondition)
  foreach ($e in $all) {
    try {
      if ($e.Current.ControlType.ProgrammaticName -eq 'ControlType.ListItem' -and $e.Current.Name -like $NameLike) { return $e }
    } catch { }
  }
  return $null
}

function Find-ChannelRows {
  param(
    [System.Windows.Automation.AutomationElement]$Root,
    [string]$NameLike = '*CCTV*'
  )
  $out = @()
  if (-not $Root) { return $out }
  $all = $Root.FindAll($script:TreeScope::Descendants, [System.Windows.Automation.Condition]::TrueCondition)
  foreach ($e in $all) {
    try {
      if ($e.Current.ControlType.ProgrammaticName -eq 'ControlType.ListItem' -and $e.Current.Name -like $NameLike) { $out += $e }
    } catch { }
  }
  return $out
}

function Expand-Element {
  param([System.Windows.Automation.AutomationElement]$El)
  if (-not $El) { return $false }
  try {
    $p = $El.GetCurrentPattern([System.Windows.Automation.ExpandCollapsePattern]::Pattern)
    $p.Expand()
    return $true
  } catch { }
  return (Invoke-Element $El)
}

function Get-ElementText {
  param([System.Windows.Automation.AutomationElement]$El)
  if (-not $El) { return '' }
  try {
    $p = $El.GetCurrentPattern($script:ValuePattern)
    return [string]$p.Value
  } catch { }
  try { return [string]$El.Current.Name } catch { return '' }
}

function Send-Key {
  param([string]$Keys)
  [System.Windows.Forms.SendKeys]::SendWait($Keys)
  Start-Sleep -Milliseconds 300
}

function Set-ActiveWindow {
  param([System.Windows.Automation.AutomationElement]$Window)
  if (-not $Window) { return }
  try { $Window.SetFocus() } catch { }
  try {
    $h = $Window.Current.NativeWindowHandle
    if ($h) {
      [NativeInput]::ShowWindow([IntPtr]$h, 9) | Out-Null
      [NativeInput]::SetForegroundWindow([IntPtr]$h) | Out-Null
    }
  } catch { }
  Start-Sleep -Milliseconds 500
}

function Click-At {
  param([int]$X, [int]$Y)
  Move-Mouse -X $X -Y $Y
  [NativeInput]::mouse_event(0x0002, 0, 0, 0, [UIntPtr]::Zero)
  [NativeInput]::mouse_event(0x0004, 0, 0, 0, [UIntPtr]::Zero)
  Start-Sleep -Milliseconds 300
}

# Set-InputText 往输入框填中文：用 ValuePattern.SetValue——Chromium 的实现
# 会发 input 事件，Vue 的 v-model 能收到（实测：设完 5 秒出 26 张卡）。
# 不要用剪贴板粘贴/键盘打字：这台云电脑上 SendKeys 发不到输入框里
#（窗口前台、焦点都对还是进不去；0.9.16 轮的粘贴法在这里行不通）。
# 注意：设完读回经常是空（元素过期），不要拿读回值验，拿搜索结果验。
function Set-InputText {
  param(
    [System.Windows.Automation.AutomationElement]$Edit,
    [string]$Text
  )
  if (-not $Edit) { return $false }
  try {
    $Edit.GetCurrentPattern($script:ValuePattern).SetValue($Text)
    return $true
  } catch { return $false }
}

function Move-Mouse {
  param([int]$X, [int]$Y)
  [NativeInput]::SetCursorPos($X, $Y) | Out-Null
  Start-Sleep -Milliseconds 200
}

function Send-Wheel {
  param([int]$Delta = -120, [int]$Clicks = 1)
  for ($i = 0; $i -lt $Clicks; $i++) {
    [NativeInput]::mouse_event([NativeInput]::MOUSEEVENTF_WHEEL, 0, 0, $Delta, [UIntPtr]::Zero)
    Start-Sleep -Milliseconds 150
  }
}

function Save-Screenshot {
  param([string]$Path, [int]$X = 0, [int]$Y = 0, [int]$Width = 0, [int]$Height = 0)
  if ($Width -le 0) { $Width = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds.Width }
  if ($Height -le 0) { $Height = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds.Height }
  $bmp = New-Object System.Drawing.Bitmap($Width, $Height)
  $g = [System.Drawing.Graphics]::FromImage($bmp)
  $g.CopyFromScreen($X, $Y, 0, 0, $bmp.Size)
  $g.Dispose()
  $dir = Split-Path $Path -Parent
  if ($dir -and -not (Test-Path $dir)) { New-Item -ItemType Directory -Path $dir -Force | Out-Null }
  $bmp.Save($Path, [System.Drawing.Imaging.ImageFormat]::Jpeg)
  $bmp.Dispose()
  return $Path
}

function Get-ScreenPixel {
  param([int]$X, [int]$Y)
  $bmp = New-Object System.Drawing.Bitmap(1, 1)
  $g = [System.Drawing.Graphics]::FromImage($bmp)
  $g.CopyFromScreen($X, $Y, 0, 0, $bmp.Size)
  $g.Dispose()
  $c = $bmp.GetPixel(0, 0)
  $bmp.Dispose()
  return $c
}

function Test-ProcessAlive {
  param([int]$Id)
  return $null -ne (Get-Process -Id $Id -ErrorAction SilentlyContinue)
}

# Hide-OwnConsole 藏起测试脚本自己的 PowerShell 控制台：2026-12-16 复测
# 截图里控制台盖住了大半个 app 窗口，截图证据不可读、还可能抢前台。
# 结果都写报告文件，控制台本来就不用看。dot-source 时自动执行。
function Hide-OwnConsole {
  try {
    $h = [NativeInput]::GetConsoleWindow()
    if ($h -ne [IntPtr]::Zero) { [void][NativeInput]::ShowWindow($h, 0) }
  } catch { }
}
Hide-OwnConsole
