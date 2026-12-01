local M = {}

---Adds two numbers.
---@param a number the first addend
---@param b number the second addend
---@return number
function M.add(a, b)
	return a + b
end

---@class Point
---@field x number
---@field y number
local Point = {}
Point.__index = Point

---Returns the distance from the origin.
---@return number
function Point:length()
	return math.sqrt(self.x * self.x + self.y * self.y)
end

---Creates a point.
---@param x number
---@param y number
---@return Point
function M.point(x, y)
	return setmetatable({ x = x, y = y }, Point)
end

return M