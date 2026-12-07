// No file the build reaches imports this one.
const main = @import("main.zig");

test "integration" {
    _ = main.add(1, 2);
}
