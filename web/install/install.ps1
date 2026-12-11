# SideEye 一鍵安裝（Windows）：irm https://sideeye.tinyyana.com/install.ps1 | iex
#
# 下載 sideeye-windows-amd64.zip 與 SHA256SUMS，雜湊相符才解壓並安裝，最後執行 sideeye.exe setup。
# 環境變數：
#   SIDEEYE_BASE_URL     下載來源，預設 https://sideeye.tinyyana.com
#   SIDEEYE_INSTALL_DIR  安裝目錄，預設 %LOCALAPPDATA%\SideEye\bin
#   SIDEEYE_SKIP_SETUP=1 只安裝執行檔，不執行 sideeye.exe setup

# 包在函式裡：$ErrorActionPreference 只影響這個函式，不會改掉呼叫端 PowerShell 的設定
function Install-SideEye {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'

    $baseUrl = 'https://sideeye.tinyyana.com'
    if ($env:SIDEEYE_BASE_URL) { $baseUrl = $env:SIDEEYE_BASE_URL }
    $baseUrl = $baseUrl.TrimEnd('/')
    $installDir = Join-Path $env:LOCALAPPDATA 'SideEye\bin'
    if ($env:SIDEEYE_INSTALL_DIR) { $installDir = $env:SIDEEYE_INSTALL_DIR }

    $arch = $env:PROCESSOR_ARCHITECTURE
    if ($env:PROCESSOR_ARCHITEW6432) { $arch = $env:PROCESSOR_ARCHITEW6432 }
    if ($arch -ne 'AMD64' -and $arch -ne 'X64') {
        throw "不支援的處理器架構 $arch，目前 Windows 只提供 x64（AMD64）版本"
    }
    # Windows PowerShell 5.1 預設可能不開 TLS 1.2
    try { [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12 } catch { }

    $archive = 'sideeye-windows-amd64.zip'
    $tmp = Join-Path ([IO.Path]::GetTempPath()) ('sideeye-install-' + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $tmp | Out-Null
    $staged = $null
    try {
        Write-Host "下載 $archive"
        Invoke-WebRequest -UseBasicParsing -Uri "$baseUrl/releases/$archive" -OutFile (Join-Path $tmp $archive)
        Invoke-WebRequest -UseBasicParsing -Uri "$baseUrl/releases/SHA256SUMS" -OutFile (Join-Path $tmp 'SHA256SUMS')

        # 校驗不過就在這裡 throw：不解壓，也不動安裝目錄裡既有的檔案
        $expected = $null
        foreach ($line in (Get-Content -LiteralPath (Join-Path $tmp 'SHA256SUMS'))) {
            if ($line -match '^([0-9a-fA-F]{64})\s+\*?(.+?)\s*$' -and $Matches[2] -ceq $archive) {
                $expected = $Matches[1]
                break
            }
        }
        if (-not $expected) { throw "SHA256SUMS 裡沒有 $archive 的有效條目，已中止安裝" }
        $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $tmp $archive)).Hash
        if ($actual -ine $expected) {
            throw "$archive 的 SHA-256 與 SHA256SUMS 不符（預期 $expected，實際 $actual），已中止安裝"
        }
        Write-Host 'SHA-256 校驗通過'

        $extract = Join-Path $tmp 'x'
        Expand-Archive -LiteralPath (Join-Path $tmp $archive) -DestinationPath $extract
        $built = Join-Path $extract 'sideeye.exe'
        if (-not (Test-Path -LiteralPath $built -PathType Leaf)) { throw "$archive 裡沒有 sideeye.exe" }

        New-Item -ItemType Directory -Force -Path $installDir | Out-Null
        # 先放在同一個目錄，驗過能執行再換上去，失敗不會留下壞掉的 sideeye.exe
        $staged = Join-Path $installDir '.sideeye.new.exe'
        Copy-Item -LiteralPath $built -Destination $staged -Force
        $version = (& $staged --version | Out-String).Trim()
        if ($LASTEXITCODE -ne 0) { throw "下載的 sideeye.exe 無法在這台機器執行：$version" }
        $exe = Join-Path $installDir 'sideeye.exe'
        try {
            Move-Item -LiteralPath $staged -Destination $exe -Force
        } catch {
            throw "無法覆蓋 $exe，若 SideEye 正在執行請先結束它再重跑安裝：$($_.Exception.Message)"
        }
        $staged = $null
        Write-Host "已安裝 $version 到 $exe"

        Add-UserPath $installDir
    } finally {
        if ($staged -and (Test-Path -LiteralPath $staged)) { Remove-Item -LiteralPath $staged -Force -ErrorAction SilentlyContinue }
        Remove-Item -LiteralPath $tmp -Recurse -Force -ErrorAction SilentlyContinue
    }

    if ($env:SIDEEYE_SKIP_SETUP -eq '1') {
        Write-Host '已略過 sideeye.exe setup（SIDEEYE_SKIP_SETUP=1）'
    } else {
        Write-Host ''
        & $exe setup
        if ($LASTEXITCODE -ne 0) {
            throw "sideeye.exe setup 沒有完成，執行檔已安裝。修好上面的錯誤後再執行一次：$exe setup"
        }
    }

    Write-Host ''
    Write-Host '裝完後三步'
    Write-Host '  1. 執行 sideeye，桌寵會停在螢幕右下角'
    Write-Host '  2. 進 Codex 輸入 /hooks，信任 SideEye 的 hook'
    Write-Host '  3. 執行 sideeye doctor，一秒確認連線'
    Write-Host ''
    Write-Host '本機已有 omp、claude 或 codex CLI 就直接沿用，免申請 API Key。'
    Write-Host '改走直連 API：把 LLM_API_KEY 寫進 %USERPROFILE%\.sideeye\env'
}

# 把安裝目錄加進使用者級 Path：已在就不動，不在就附加到尾端，不改寫也不截斷既有內容
function Add-UserPath([string]$dir) {
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
    try {
        # 讀未展開的原始值，寫回時才不會把 %USERPROFILE% 之類的變數展開成固定路徑
        $raw = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
        $target = $dir.TrimEnd('\')
        $present = $false
        foreach ($entry in ($raw -split ';')) {
            if ($entry -and ([Environment]::ExpandEnvironmentVariables($entry)).TrimEnd('\') -ieq $target) { $present = $true; break }
        }
        if (-not $present) {
            $joined = $dir
            if ($raw) { $joined = $raw.TrimEnd(';') + ';' + $dir }
            $key.SetValue('Path', $joined, [Microsoft.Win32.RegistryValueKind]::ExpandString)
            # 寫登錄不會通知其他程式；設定再清除一個暫時變數可觸發環境變更廣播
            [Environment]::SetEnvironmentVariable('SIDEEYE_PATH_REFRESH', '1', 'User')
            [Environment]::SetEnvironmentVariable('SIDEEYE_PATH_REFRESH', $null, 'User')
            Write-Host "已把 $dir 加進使用者 Path，新開的終端機生效"
        }
    } finally {
        $key.Close()
    }
    $inSession = $false
    foreach ($entry in ($env:Path -split ';')) {
        if ($entry.TrimEnd('\') -ieq $dir.TrimEnd('\')) { $inSession = $true; break }
    }
    if (-not $inSession) { $env:Path = $env:Path.TrimEnd(';') + ';' + $dir }
}

Install-SideEye
