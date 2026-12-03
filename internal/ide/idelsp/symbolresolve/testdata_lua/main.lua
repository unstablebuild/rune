local util = require("util")
local strings = require "pkg.strings"
local core = require("plugin.core")

local p = util.Point.new(3, 4)
print(util.add(1, 2), strings.trim("  x  "), p:length())
print(math.sqrt(2), string.rep("-", 3))
core.setup({})