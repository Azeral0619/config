local wezterm = require('wezterm')
local platform = require('utils.platform')
local domains = require('config.domains')

---@type Config
local options = {
   default_prog = {},
   launch_menu = {},
}

if platform.is_win then
   options.default_prog = { 'pwsh', '-NoLogo' }
   options.launch_menu = {
      { label = 'PowerShell Core', args = { 'pwsh', '-NoLogo' } },
      { label = 'PowerShell Desktop', args = { 'powershell' } },
      { label = 'Command Prompt', args = { 'cmd' } },
      -- { label = 'Nushell', args = { 'nu' } },
      -- { label = 'Msys2', args = { 'ucrt64.cmd' } },
      -- {
      --   label = 'Git Bash',
      --   args = { 'C:\\Users\\kevin\\scoop\\apps\\git\\current\\bin\\bash.exe' },
      -- },
   }
elseif platform.is_mac then
   options.default_prog = { '/opt/homebrew/bin/fish', '-l' }
   options.launch_menu = {
      { label = 'Bash', args = { 'bash', '-l' } },
      { label = 'Fish', args = { '/opt/homebrew/bin/fish', '-l' } },
      { label = 'Nushell', args = { '/opt/homebrew/bin/nu', '-l' } },
      { label = 'Zsh', args = { 'zsh', '-l' } },
   }
elseif platform.is_linux then
   options.default_prog = { 'fish', '-l' }
   options.launch_menu = {
      { label = 'Bash', args = { 'bash', '-l' } },
      { label = 'Fish', args = { 'fish', '-l' } },
      { label = 'Zsh', args = { 'zsh', '-l' } },
   }
end

local function append_ssh_hosts(menu)
   local ssh_config = wezterm.home_dir .. '/.ssh/config'
   local f = io.open(ssh_config, 'r')
   if not f then
      return
   end
   local seen = {}
   for line in f:lines() do
      line = line:gsub('\r$', '')
      local hosts = line:match('^%s*[Hh][Oo][Ss][Tt]%s+(.+)$')
      if hosts then
         hosts = hosts:gsub('#.*$', '')
         for host in hosts:gmatch('%S+') do
            if not host:find('[*?%!]') and not seen[host] then
               seen[host] = true
               table.insert(menu, {
                  label = 'SSH: ' .. host,
                  args = { 'ssh', host },
               })
            end
         end
      end
   end
   f:close()
end

-- When built-in SSH domains are disabled in config/domains.lua (use_builtin_ssh = false),
-- expose ~/.ssh/config hosts via system `ssh` instead.
if domains.ssh_domains ~= nil and #domains.ssh_domains == 0 then
   append_ssh_hosts(options.launch_menu)
end

return options
