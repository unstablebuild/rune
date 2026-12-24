local impl = require("pkg.strings.impl")

local function trim(s)
	return (s:gsub("^%s+", ""):gsub("%s+$", ""))
end

return { trim = trim, pad = impl.pad }