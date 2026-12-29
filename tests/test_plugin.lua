-- Tests for the rex plugin module, with a stand-in for rex. Run from the repo:
--   lua tests/test_plugin.lua
local actions, keys, ran, result = {}, {}, nil, nil
rex = {
  action = function(a) actions[a.name] = a end,
  bind = function(key, name) keys[key] = name end,
  exec = function(argv, opts) ran = { argv = argv, opts = opts }; return result end,
}

local here = arg[0]:match("^(.*)/tests/[^/]*$") or "."
package.path = here .. "/lua/?/init.lua;" .. package.path
local plugin = require("rex-portside")

local function fails(pattern, f, ...)
  local ok, err = pcall(f, ...)
  assert(not ok and tostring(err):find(pattern), "expected an error with " .. pattern .. ", got " .. tostring(err))
end

plugin.setup()
assert(keys["cmd+shift+o"] == "portside_toggle")
assert(actions.portside_auto_on and actions.portside_auto_off)
result = { ok = true, stderr = "" }
actions.portside_toggle.run({ block_id = "block:1" })
assert(table.concat(ran.argv, " ") == "/usr/bin/env python3 " .. here .. "/bin/portside toggle --block block:1")
assert(io.open(ran.argv[3])):close()
assert(ran.opts.env.PORTSIDE_WIDTH == nil)

result = { ok = false, stderr = "portside: went wrong\n" }
fails("portside: went wrong$", actions.portside_toggle.run, { block_id = "block:1" })
result = nil
fails("portside: ", actions.portside_toggle.run, { block_id = "block:1" })

keys, result = {}, { ok = true, stderr = "" }
plugin.setup({ key = false, width = 40, open = "my-open" }, { dir = "/amber/rex-portside" })
assert(next(keys) == nil)
actions.portside_auto_on.run({})
assert(table.concat(ran.argv, " ") == "/usr/bin/env python3 /amber/rex-portside/bin/portside auto on")
assert(ran.opts.env.PORTSIDE_WIDTH == "40" and ran.opts.env.PORTSIDE_OPEN == "my-open")

fails("unknown option wdith", plugin.setup, { wdith = 1 })
fails("option key can't be true", plugin.setup, { key = true })
fails("option width can't be wide", plugin.setup, { width = "wide" })
print("plugin: ok")
