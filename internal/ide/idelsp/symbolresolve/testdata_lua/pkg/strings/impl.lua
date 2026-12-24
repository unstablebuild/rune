local M = {}

function M.pad(s, n)
	return s .. string.rep(" ", n - #s)
end

return M