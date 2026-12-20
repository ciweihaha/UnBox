$ErrorActionPreference = 'Continue'
$log = 'C:\temp\unbox-hot-build.log'
function Log($s) { "$(Get-Date -Format 'HH:mm:ss') $s" | Out-File $log -Encoding utf8 -Append }
Log 'start'
# 1) Go toolchain
if (-not (Test-Path 'C:\temp\go127\go\bin\go.exe')) {
  Log 'downloading go'
  Invoke-WebRequest 'https://go.dev/dl/go1.27.4.windows-amd64.zip' -OutFile 'C:\temp\go127.zip' -UseBasicParsing
  Log "go zip $((Get-Item 'C:\temp\go127.zip').Length)"
  Expand-Archive 'C:\temp\go127.zip' -DestinationPath 'C:\temp\go127' -Force
}
$env:PATH = "C:\temp\go127\go\bin;$env:USERPROFILE\go\bin;$env:PATH"
Log (& go version)
# 2) source master zip
Log 'downloading source'
Invoke-WebRequest 'https://codeload.github.com/ciweihaha/UnBox/zip/refs/heads/master' -OutFile 'C:\temp\unbox-master.zip' -UseBasicParsing
Log "src zip $((Get-Item 'C:\temp\unbox-master.zip').Length)"
if (Test-Path 'C:\temp\unbox-hot-src') { Remove-Item 'C:\temp\unbox-hot-src' -Recurse -Force }
Expand-Archive 'C:\temp\unbox-master.zip' -DestinationPath 'C:\temp\unbox-hot-src' -Force
$repo = 'C:\temp\unbox-hot-src\UnBox-master'
Set-Location $repo
Log "hotList exists: $(Test-Path frontend\src\hotList.ts)"
# 3) frontend deps + build
Set-Location frontend
& npm ci --no-audit --no-fund > 'C:\temp\unbox-hot-npm.log' 2>&1
Log "npm ci exit $LASTEXITCODE"
& npm run build >> 'C:\temp\unbox-hot-npm.log' 2>&1
Log "npm build exit $LASTEXITCODE"
Set-Location $repo
# bindings (gitignore generated)
& wails3 generate bindings -ts -i > 'C:\temp\unbox-hot-bindings.log' 2>&1
Log "bindings exit $LASTEXITCODE"
# 4) go test + build production exe
& go test ./... -count=1 > 'C:\temp\unbox-hot-gotest.log' 2>&1
Log "go test exit $LASTEXITCODE"
New-Item -ItemType Directory -Path 'C:\temp\unbox-hot' -Force | Out-Null
& go build -tags production -ldflags '-X github.com/unbox/unbox/internal/shell.appVersion=0.9.18' -o 'C:\temp\unbox-hot\UnBox-0.9.18-hot-test.exe' ./cmd/unbox > 'C:\temp\unbox-hot-gobuild.log' 2>&1
Log "go build exit $LASTEXITCODE"
if (Test-Path 'C:\temp\unbox-hot\UnBox-0.9.18-hot-test.exe') {
  $f = Get-Item 'C:\temp\unbox-hot\UnBox-0.9.18-hot-test.exe'
  Log "exe $($f.Length) sha $((Get-FileHash $f.FullName -Algorithm SHA256).Hash)"
}
Log 'done'
