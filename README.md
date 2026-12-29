# envctl — 跨平台个人配置与软件环境管理系统

一套共用 Go 核心基座的个人环境管理系统，原生支持 **Linux / macOS / Windows**，解决系统包管理器仓库不全、软件手动安装难以维护与更新、以及跨机器配置同步的问题。

## 核心特性

1. **跨平台共用基座（Linux / macOS / Windows）**
   - 单一 Go 二进制，内置 vendored 依赖（`go build -mod=vendor` 可完全离线编译）。
   - 提供轻量引导脚本：[bootstrap.sh](bootstrap.sh)（Linux/macOS）与 [bootstrap.ps1](bootstrap.ps1)（Windows PowerShell）。
2. **多方式声明式软件安装（[recipes/](recipes/)）**
   - 同一软件可声明多种安装方式，例如 [recipes/fish.yaml](recipes/fish.yaml) 在 Ubuntu 上同时提供：
     - `apt-ppa`：添加 `ppa:fish-shell/release-4`（开启镜像时自动替换为中科大 PPA 镜像）
     - `apt`：系统默认源
     - `github-release`：直接下载静态二进制到 `~/.local/bin`
     - `source`：拉取源码用 CMake 编译安装到 `~/.local/opt/fish`
     - 以及 `pacman` / `dnf` / `zypper` / `brew`
   - 安装时自动按平台过滤兼容方式，可通过 `--method <id>` 指定，或 `--choose` 交互选择。
3. **按本机安装方式智能更新（`state.json` 追踪）**
   - 每次安装或纳管（`adopt`）都会将本机的实际安装方式（`method_id`、`method_kind`、`pkg_manager`、`install_dir`、`version` 等）记录在本地状态文件（Unix: `~/.local/state/envctl/state.json`，Windows: `%LOCALAPPDATA%\state\envctl\state.json`）。
   - 执行 `envctl update` 时严格按照本地记录的方式执行对应升级：
     - 包管理器安装的 → 调用 `apt` / `brew` / `pacman` / `dnf` / `scoop` / `winget` 升级
     - GitHub Release / Archive 二进制安装的 → 检查最新版本号，自动重新下载并原子替换原 `install_dir`
     - 源码编译安装的 → 拉取最新代码并重新编译安装到原目录
     - `cargo` / `go_install` / `npm` / `pip` / `script` → 调用对应生态升级命令
     - `detect`（CUDA / TensorRT / 已有 Miniconda 等外部软件）→ 保留外部管理，跳过覆盖
4. **非 PATH 目录的自动 Shell 环境管理**
   - 安装到非标准 PATH 目录（如 `~/.local/opt/nvim/bin`、`/opt/nvim/bin`、`/usr/local/cuda/bin`、`/opt/TensorRT/lib` 等）时，自动统一生成并维护：
     - **Fish**：`~/.config/fish/conf.d/90-envctl.fish`
     - **Bash / Zsh**：生成 `~/.config/envctl/env.sh`，并在 `~/.bashrc` / `~/.zshrc` 中维护受保护的 `# >>> envctl initialize >>>` 区块（不破坏原有内容）
     - **Windows PowerShell**：生成 `%APPDATA%\envctl\env.ps1`（自动加载 `user-profile.ps1` 中的 `oh-my-posh` / 补全模块），注入 `$PROFILE`（自动适配 OneDrive 文档目录重定向），并同步写入 Windows 用户级 `PATH` 与环境变量
5. **混合模式 Dotfiles 同步（[configs/manifest.yaml](configs/manifest.yaml)）**
   - `symlink`：静态配置（`fish` 函数与提示符、`nvim`、`zellij`、`btop`、自定义脚本）双向符号链接；Windows 无管理员/开发者模式权限时自动降级为 `copy`。
   - `template`：含路径/用户信息/国内镜像差异的配置（`.gitconfig`、`pip.conf`、`cargo/config.toml`、`.npmrc`、`.condarc`、`var.fish`）使用 Go `text/template` 渲染。
   - `copy` + `envctl config capture`：支持将本机修改反向回写到仓库；覆盖前自动备份到 `~/.local/state/envctl/backups/`。
6. **国内镜像源一键切换 & 外部工具探测**
   - 支持 USTC / TUNA / GoProxy / HF-Mirror / Launchpad PPA 代理 / GitHub Proxy，可通过 [envctl.yaml](envctl.yaml)、`~/.config/envctl/local.yaml` 或命令行 `--mirrors=false` 随时开关。
   - 内置 `cuda`、`tensorrt`、`miniconda` 等外部安装目录自动探测与环境变量生成。

---

## 快速开始

### 新电脑一键搭建

**Linux / macOS：**
```bash
git clone <your-repo-url> ~/config
cd ~/config
./bootstrap.sh init-local          # 交互设置 Git 用户名/邮箱、是否启用国内镜像等（不入库）
./bootstrap.sh apply --profile dev # 安装 dev 环境软件 + 部署配置 + 同步 Shell 环境
```

**Windows (PowerShell)：**
```powershell
git clone <your-repo-url> $HOME\config
cd $HOME\config
.\bootstrap.ps1 init-local
.\bootstrap.ps1 apply --profile windows
```

### 已有电脑直接纳管（无需重装）

```bash
./bootstrap.sh adopt        # 自动扫描本机已安装的 fish / nvim / rg / go / cuda / tensorrt 等并推断安装方式
envctl status               # 查看系统环境、已纳管软件与配置文件状态
envctl env show             # 预览生成的 Shell 环境脚本
envctl env sync             # 同步写入 fish / bash / zsh / PowerShell 环境配置
```

---

## 常用命令

```bash
# 查看所有可用软件配方及当前系统支持的安装方式
envctl list
envctl list --methods

# 安装单个或多个软件（支持交互选择方式、指定方式、自定义目录、预览）
envctl install fish --choose
envctl install fish --method apt-ppa
envctl install fish --method source --dir ~/.local/opt/fish
envctl install neovim --method github-release --dry-run

# 按各软件本机记录的安装方式执行更新
envctl update              # 更新所有已追踪软件
envctl update neovim fish  # 更新指定软件
envctl update --force      # 强制重新下载/构建

# Dotfiles 管理
envctl config status                         # 检查配置漂移
envctl config apply                          # 部署所有适配当前 OS 的配置
envctl config capture                        # 将 copy 模式的本机修改同步回仓库
envctl config add ~/.tmux.conf --name tmux   # 将新配置纳入仓库与 manifest.yaml

# Shell 环境变量管理
envctl env show --shell fish
envctl env show --shell bash
envctl env show --shell powershell
envctl env sync

# 诊断与检查
envctl doctor
```

---

## 目录结构

```text
.
├── cmd/envctl/          # CLI 入口
├── internal/
│   ├── cli/             # 子命令实现
│   ├── config/          # 全局配置、local.yaml 合并、profile 继承
│   ├── platform/        # OS/Arch/发行版/包管理器/Shell 探测
│   ├── state/           # 本机安装状态持久化 (state.json)
│   ├── recipe/          # YAML 配方解析、平台匹配与依赖拓扑排序
│   ├── installer/       # 多方式安装、按本机方式更新、已有工具 adopt
│   ├── shellenv/        # Fish / Bash / Zsh / PowerShell 环境管理
│   ├── dotfiles/        # 混合模式部署、模板渲染、备份、状态与反向 capture
│   └── ui/              # 终端交互、表格与 Dry-Run 输出
├── recipes/             # 声明式软件配方（fish, neovim, go, rust, fzf, rg, cuda...）
├── profiles/            # 场景组合（base, dev, ml, windows）
├── configs/             # 个人配置与模板（manifest.yaml + dotfiles）
├── bootstrap.sh         # Linux / macOS 引导脚本
├── bootstrap.ps1        # Windows 引导脚本
├── envctl.yaml          # 全局配置与国内镜像默认参数
└── scripts/build-all.sh # 一键交叉编译 Linux/macOS/Windows (amd64/arm64)
```

---

## 交叉编译全平台二进制

```bash
make build-all
# 输出位于 dist/envctl-{linux,darwin,windows}-{amd64,arm64}[.exe]
```

## 扩展新软件

只需在 `recipes/<name>.yaml` 新增一个 YAML 文件（参考 [recipes/fish.yaml](recipes/fish.yaml) 或 [recipes/neovim.yaml](recipes/neovim.yaml)），无需修改 Go 代码即可自动获得多方式安装、状态追踪、按方式更新与 PATH 管理能力。
