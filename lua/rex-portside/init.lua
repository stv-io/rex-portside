-- rex-portside: a rex action that opens and closes the Portside panel, and its key.
-- The work is done by bin/portside, next to this folder.

local M = {}

local DEFAULTS = {
  key   = "cmd+shift+o", -- false: no key, only the command palette
  width = nil,           -- the panel's width in columns (30)
  open  = nil,           -- the command that opens a URL ("open", or "xdg-open" on Linux)
  bin   = nil,           -- path to bin/portside, if it isn't in this checkout
}

local TYPES = {
  key   = { string = true, boolean = true },
  width = { number = true },
  open  = { string = true },
  bin   = { string = true },
}

-- <checkout>/lua/rex-portside/init.lua -> <checkout>
local function checkout()
  local file = debug.getinfo(1, "S").source:gsub("^@", "")
  return file:match("^(.*)/lua/rex%-portside/init%.lua$")
end

local function portside(cfg, argv)
  local command = { cfg.bin }
  for _, a in ipairs(argv) do command[#command + 1] = a end
  local r, err = rex.exec(command, {
    timeout = 10,
    env = {
      -- rex starts with a short PATH.
      PATH = (os.getenv("PATH") or "") .. ":/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin",
      PORTSIDE_WIDTH = cfg.width and tostring(cfg.width) or nil,
      PORTSIDE_OPEN = cfg.open,
    },
  })
  if not r then
    error("portside: can't run " .. cfg.bin .. " (" .. tostring(err) .. "). With Amber, add the build line from the README")
  end
  if not r.ok then
    error(r.timed_out and "portside: no answer in 10 seconds" or (r.stderr:gsub("%s+$", "")))
  end
end

---@param opts? table key, width, open, bin
---@param ctx? table what Amber passes: ctx.dir is the checkout
function M.setup(opts, ctx)
  local cfg = {}
  for k, v in pairs(DEFAULTS) do cfg[k] = v end
  for k, v in pairs(opts or {}) do
    if not TYPES[k] then error("rex-portside: unknown option " .. tostring(k)) end
    if not TYPES[k][type(v)] or v == true then
      error("rex-portside: option " .. k .. " can't be " .. tostring(v))
    end
    cfg[k] = v
  end
  local dir = ctx and ctx.dir or checkout()
  cfg.bin = cfg.bin or dir and dir .. "/bin/portside"
  if not cfg.bin then error("rex-portside: can't find bin/portside, set the bin option") end

  rex.action{
    name = "portside_toggle", category = "Portside",
    title = "Toggle Portside",
    description = "Open or close the panel of this tab's local servers and crit reviews",
    keywords = "ports urls localhost servers crit tailscale",
    run = function(c) portside(cfg, { "toggle", "--block", c.block_id }) end,
  }
  rex.action{
    name = "portside_auto_on", category = "Portside",
    title = "Portside: Open When a Crit Review Starts",
    description = "Installs a LaunchAgent that opens the panel in the review's tab (macOS)",
    run = function() portside(cfg, { "auto", "on" }) end,
  }
  rex.action{
    name = "portside_auto_off", category = "Portside",
    title = "Portside: Stop Opening by Itself",
    run = function() portside(cfg, { "auto", "off" }) end,
  }
  if cfg.key then rex.bind(cfg.key, "portside_toggle") end
end

return M
