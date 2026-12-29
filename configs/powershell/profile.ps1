# Managed by envctl (source: configs/powershell/profile.ps1)
# Automatically sourced by envctl's env.ps1 from your PowerShell $PROFILE.

# 1. Git 命令与分支名 Tab 补全（不需要可直接删；放在 oh-my-posh 之前防冲突）
if (Get-Module -ListAvailable -Name posh-git) {
    Import-Module -Name posh-git
}

# 2. Oh My Posh 主题
if (Get-Command oh-my-posh -ErrorAction SilentlyContinue) {
    $theme = if ($env:POSH_THEMES_PATH) { Join-Path $env:POSH_THEMES_PATH 'powerlevel10k_lean.omp.json' } else { '' }
    if ($theme -and (Test-Path -LiteralPath $theme)) {
        oh-my-posh init pwsh --config $theme | Invoke-Expression
    } else {
        oh-my-posh init pwsh | Invoke-Expression
    }
}

# 3. 列表图标与 Scoop 补全
if (Get-Module -ListAvailable -Name Terminal-Icons) {
    Import-Module -Name Terminal-Icons
}
if (Get-Module -ListAvailable -Name scoop-completion) {
    Import-Module -Name scoop-completion
}

# 4. vcpkg 补全（自动定位 Scoop 目录；不用 vcpkg 可整段删除）
$scoopRoot = $env:SCOOP
if (-not $scoopRoot) {
    $scoopCmd = Get-Command scoop.ps1 -ErrorAction SilentlyContinue
    if ($scoopCmd) {
        $scoopRoot = (Get-Item $scoopCmd.Path).Directory.Parent.FullName
    }
}
$vcpkgCandidates = @()
if ($scoopRoot) { $vcpkgCandidates += Join-Path $scoopRoot 'apps\vcpkg\current\scripts\posh-vcpkg' }
$vcpkgCandidates += 'D:\Programs\Scoop\apps\vcpkg\current\scripts\posh-vcpkg'
foreach ($vcpkgHook in $vcpkgCandidates) {
    if (Test-Path -LiteralPath $vcpkgHook) {
        Import-Module $vcpkgHook
        break
    }
}

# 5. 终端代理快捷开关
function proxy_on {
    param(
        [int]$Port = 7890,
        [string]$HostAddr = '127.0.0.1'
    )
    $env:HTTP_PROXY  = "http://${HostAddr}:${Port}"
    $env:HTTPS_PROXY = "http://${HostAddr}:${Port}"
    Write-Host "Proxy ON (${HostAddr}:${Port})" -ForegroundColor Green
}

function proxy_off {
    Remove-Item Env:HTTP_PROXY, Env:HTTPS_PROXY -ErrorAction SilentlyContinue
    Write-Host 'Proxy OFF' -ForegroundColor Yellow
}

# 若希望新开终端默认开启代理，取消下一行注释：
# proxy_on
