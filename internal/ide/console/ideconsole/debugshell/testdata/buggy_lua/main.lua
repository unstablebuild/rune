-- Tiny program with a deliberate off-by-one bug used by the lua-debug
-- e2e tests. sum_to iterates one past n, so sum_to(5) returns 21
-- instead of 15.
--
-- other reuses the same local names (n, total) so the tests can verify
-- scope filtering. always_false has a single literal-only statement.
--
-- main's `return result` is a breakpoint target after the print: the
-- adapter exits as soon as the debuggee does and drops the events still
-- in flight, so the output is checked while the debuggee is stopped.
--
-- With the single argument "wait", main loops calling sum_to forever so
-- the attach test can connect and hit a breakpoint inside sum_to.

local function sum_to(n)
	local total = 0

	for i = 1, n + 1 do
		total = total + i
	end
	return total
end

local function other(n)
	local total = n * 2
	return total
end

local function always_false()
	return false
end

local function main(mode)
	if mode == "wait" then
		while true do
			sum_to(5)
			other(3)
			always_false()
			os.execute("sleep 0.05")
		end
	end
	local result = sum_to(5)
	print("Sum: " .. result)
	return result
end

main(...)

-- trailing comment: a breakpoint target past the last statement