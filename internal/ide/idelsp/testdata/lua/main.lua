local util = require("util")
local mod = require("mod")

local total = util.add(1, 2)
print(total, mod.hello(), util.point(3, 4):length())

vim.notify("loaded")