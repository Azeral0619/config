local wezterm = require('wezterm')
local platform = require('utils.platform')

-- SSH backend toggle for hosts in ~/.ssh/config:
--   false (default): launch via system `ssh <host>` in config/launch.lua
--                    (supports OpenSSH ProxyJump / ProxyCommand / ForwardX11)
--   true           : use WezTerm built-in libssh-rs SSH / SSHMUX domains
local use_builtin_ssh = false

---@type Config
local options = {
   -- ref: https://wezfurlong.org/wezterm/multiplexing.html#unix-domains
   unix_domains = {},

   -- ref: https://wezfurlong.org/wezterm/config/lua/WslDomain.html
   wsl_domains = {},
}

-- ref: https://wezfurlong.org/wezterm/config/lua/SshDomain.html
-- Omit ssh_domains when use_builtin_ssh = true so WezTerm auto-discovers SSH/SSHMUX domains;
-- set {} when false to disable built-in domains and delegate ~/.ssh/config hosts to config/launch.lua.
if not use_builtin_ssh then
   options.ssh_domains = {}
end

if platform.is_win then
   -- auto-discover all installed WSL distributions (default user & shell)
   options.wsl_domains = wezterm.default_wsl_domains()
end

return options
