# Build-Release0918.ps1 — 笔记本本地构建 UnBox 0.9.18（Actions 禁用时的发版构建）。
# 前置：仓库在 C:\temp\unbox-src\UnBox-git（已 git 同步到 master），
# Go 在 C:\Program Files\Go 或 C:\temp\go127\go，node 在 TeleAgent runtimes。
$ErrorActionPreference = 'Continue'
$OutDir = 'C:\temp\unbox0918'
New-Item -ItemType Directory -Path $OutDir -Force | Out-Null
$Log = Join-Path $OutDir 'build0918.log'
function Log($s) { "$(Get-Date -Format 'HH:mm:ss') $s" | Out-File $Log -Encoding utf8 -Append }
Log 'build start'
$env:Path = "C:\Program Files\Go\bin;C:\temp\go127\go\bin;$env:USERPROFILE\go\bin;$env:USERPROFILE\.local\share\TeleAgent\runtimes\node;C:\Program Files\Git\cmd;$env:Path"
$env:GOPROXY = 'https://mirrors.aliyun.com/goproxy,direct'
$env:GOSUMDB = 'off'
$env:VERSION = '0.9.18'
$env:HTTPS_PROXY = 'http://127.0.0.1:10809'
$env:HTTP_PROXY = 'http://127.0.0.1:10809'
$repo = 'C:\temp\unbox-src\UnBox-git'
Set-Location $repo
Log "go: $(go version 2>&1)"
Log "node: $(node --version 2>&1)"
Log "hotList: $(Test-Path frontend\src\hotList.ts)"
Set-Location frontend
& npm ci --no-audit --no-fund > "$OutDir\npm0918.log" 2>&1
Log "npm ci exit $LASTEXITCODE"
& npm test >> "$OutDir\npm0918.log" 2>&1
Log "npm test exit $LASTEXITCODE"
& npm run build >> "$OutDir\npm0918.log" 2>&1
Log "npm build exit $LASTEXITCODE"
Set-Location $repo
& wails3 generate bindings -ts -i > "$OutDir\bindings0918.log" 2>&1
Log "bindings exit $LASTEXITCODE"
& go test ./... -count=1 > "$OutDir\gotest0918.log" 2>&1
Log "go test exit $LASTEXITCODE"
& go vet ./... > "$OutDir\govet0918.log" 2>&1
Log "go vet exit $LASTEXITCODE"
& wails3 task windows:build > "$OutDir\wails0918.log" 2>&1
Log "wails build exit $LASTEXITCODE"
$exe = Join-Path $repo 'bin\UnBox.exe'
if (Test-Path $exe) {
  Copy-Item $exe "$OutDir\UnBox-0.9.18.exe" -Force
  $f = Get-Item "$OutDir\UnBox-0.9.18.exe"
  Log "exe $($f.Length) sha $((Get-FileHash $f.FullName -Algorithm SHA256).Hash)"
}
Log 'build done'
