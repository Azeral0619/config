local wezterm = require('wezterm')
local platform = require('utils.platform')

---@type Config
local options = {
   -- ref: https://wezfurlong.org/wezterm/config/lua/SshDomain.html
   -- ssh_domains omitted: WezTerm auto-discovers hosts from ~/.ssh/config

   -- ref: https://wezfurlong.org/wezterm/multiplexing.html#unix-domains
   unix_domains = {},

   -- ref: https://wezfurlong.org/wezterm/config/lua/WslDomain.html
   wsl_domains = {},
}

if platform.is_win then
   -- auto-discover all installed WSL distributions (default user & shell)
   options.wsl_domains = wezterm.default_wsl_domains()
end

return options
