local M = {}

---@class Point
local Point = {}
Point.__index = Point

function Point.new(x, y)
	return setmetatable({ x = x, y = y }, Point)
end

function Point:length()
	return math.sqrt(self.x * self.x + self.y * self.y)
end

function M.add(a, b)
	return a + b
end

function M.sub(a, b)
	return a - b
end

local function clamp(v, lo, hi)
	return math.max(lo, math.min(hi, v))
end

M.Point = Point
M.clamp = clamp

return M