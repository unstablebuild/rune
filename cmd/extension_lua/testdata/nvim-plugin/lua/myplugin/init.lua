local M = {}

function M.setup()
  vim.api.nvim_create_user_command("Hello", function() end, {})
end

return M
