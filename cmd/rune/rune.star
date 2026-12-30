# Rune default configuration, in Starlark form.
#
# Box-drawing frame characters used by the terminal-specific overrides below.
TUI_FRAME_CHARSET = {
    "horizontaltop":    "─",
    "horizontalbottom": "─",
    "verticalright":    "│",
    "verticalleft":     "│",
    "topleft":          "┌",
    "topright":         "┐",
    "bottomleft":       "└",
    "bottomright":      "┘",
}

# GUI frame characters used by the default window-manager configuration.
#
# Any frame charset may also name an image for each slot in a "graphics"
# table, drawn by the GUI over the slot's character. The terminal UI, and
# an image that fails to load, shows the character. Images are not tinted
# by frame_attr, dimming or b&w. For example:
#
#     "graphics": {
#         "mode":             "replace",
#         "topleft":          "file:///path/to/topleft.png",
#         "topright":         "file:///path/to/topright.png",
#         "bottomleft":       "file:///path/to/bottomleft.png",
#         "bottomright":      "file:///path/to/bottomright.png",
#         "horizontaltop":    "https://example.com/frame/top.png",
#         "horizontalbottom": "https://example.com/frame/bottom.png",
#         "verticalleft":     "https://example.com/frame/left.png",
#         "verticalright":    "https://example.com/frame/right.png",
#     },
#
# "mode" is "replace", the default, to hide the character under each
# image, or "overlay" to keep it showing through the image's transparent
# pixels. Every other "graphics" table takes the same "mode".
GUI_FRAME_CHARSET = {
    "horizontaltop":    "▔",
    "horizontalbottom": "▁",
    "verticalright":    "▕",
    "verticalleft":     "▏",
    "topleft":          "🭽",
    "topright":         "🭾",
    "bottomleft":       "🭼",
    "bottomright":      "🭿",
}

def quick_menu_button(icon, title, command):
    return {
        "title": title, "command": command,
        "sprite": {state: "builtin://quickmenu/" + state + "/" + icon + ".png"
                   for state in ["idle", "hover", "pressed"]},
    }

def merge(base, overrides):
    """Recursive dict merge; `overrides` values win at every level."""
    out = dict(base)
    for k, v in overrides.items():
        if k in out and type(out[k]) == "dict" and type(v) == "dict":
            out[k] = merge(out[k], v)
        else:
            out[k] = v
    return out

def attr(fg = None, bg = None, flags = None, flag = None):
    """Build a text-attribute dict.

    All arguments are optional; only those explicitly passed show up in the
    result. `flags` may be a single string ("bold") or a list of strings
    (["bold", "italic"]), and `flag` is accepted as a legacy alias for the
    singular form. The rune config loader accepts both.
    """
    out = {}
    if fg != None:
        out["fg"] = fg
    if bg != None:
        out["bg"] = bg
    if flag != None:
        out["flag"] = flag
    if flags != None:
        out["flags"] = flags
    return out

config = {
    # Logging file path. This property is not reloaded on reloadWorkspace.
    "log_path":  "~/.rune/debug.log",
    # Log level. This property is not reloaded on reloadWorkspace.
    "log_level": "info",
    # Whether to use the system clipboard or Rune's in-memory clipboard.
    "clipboard": "system",
    # How an http(s) link opens when clicked: "system" opens the system
    # browser, "clipboard" copies it, and any other value is a Rune command
    # run with $URL set to the link, e.g. "! open $URL" or "browser $URL".
    "meta_open_url": "system",
    # LSP configuration.
    "lsp": {
        # Icons used by the auxiliary bar when LSP diagnostics are displayed.
        "icons": {
            "error":       "✖",
            "warning":     "▲",
            "information": "◉",
            "hint":        "󰌵",
        },
    },
    # LLM models configuration. The router reads these keys directly to
    # construct provider clients. Each provider sub-key carries the bits
    # specific to that backend (base_url, ...). Legacy top-level
    # `openai`/`anthropic` blocks live in rune-agent's own settings tree
    # and are NOT consulted here.
    "models": {
        # Global sampling and budgeting parameters.
        "temperature":           0,
        "top_p":                 0,
        "max_tokens":            0,
        "max_completion_tokens": 0,
        "frequency_penalty":     0,
        "presence_penalty":      0,
        # Reasoning summary preference for providers that support it.
        # Valid: "auto", "concise", "detailed", "disabled".
        "reasoning_summary":     "auto",
        # When True, the router logs HTTP request/response details.
        "debug_http":            False,
        "openai": {
            "base_url": "",
        },
        "anthropic": {
            "base_url":      "",
            # "ephemeral", "5m", "1h", or "" to disable prompt caching.
            "cache_control": "",
        },
        "gemini": {
        },
        "bedrock": {
            # Named profile from the shared AWS config files. Empty uses
            # the default credential chain. API keys and their regions are
            # stored via `models providers bedrock add <name> <region>`.
            "profile":       "",
            # Override the Bedrock runtime endpoint (VPC endpoint or
            # gateway). Empty uses the standard regional endpoint.
            "base_url":      "",
            # "default" enables prompt caching, "" disables it.
            "cache_control": "",
        },
        "codex": {
            # OpenAI models via a ChatGPT Codex subscription (browser
            # sign-in, no api_key). Sign in with `models providers codex
            # login`. The "openai" block above bills the same models by
            # API key instead.
            "base_url": "",
        },
        "claude": {
            # Anthropic (Claude) models via a Claude Pro/Max subscription
            # (browser sign-in, no api_key). Sign in with `models
            # providers claude login`. The "anthropic" block above bills
            # the same models by API key instead.
            "base_url": "",
        },
        "custom": {
            "url":     "",
            "api_key": "",
            # Map of model name -> context window in tokens.
            "available_models": {},
        },
        "local": {
            # Local GGUF model cache root. Empty means $RUNE_DATADIR/models.
            "models_cache_dir":   "",
            # Logical batch size (--batch-size). 0 picks the server default.
            "batch_size":         0,
            # Number of layers to offload to the GPU. Negative offloads
            # every layer the backend supports.
            "n_gpu_layers":       -1,
            # Generation thread count (--threads). 0 lets the server pick.
            "threads":            0,
            # Enable flash-attention when supported by the backend.
            "flash_attention":    False,
            # Caps tokens generated per completion. 0 means "until EOG".
            "max_output_tokens": 0,
            # Overrides the chat template embedded in the GGUF.
            "chat_template":      "",
            # Minimum chunk size (tokens) for KV-cache shift-reuse. 0
            # disables shift-reuse (falls back to LCP-only matching).
            "n_cache_reuse":      0,
            # Loopback address llama-server binds to. Empty means 127.0.0.1.
            "host":               "",
            # Explicit path to the llama-server binary. Empty resolves it
            # via `pkg install llama-server`, then $PATH.
            "server_bin_path":    "",
            # Maximum number of local model servers running at once. When a
            # new model would exceed the cap the least-recently-used idle
            # server is stopped. 0 uses the built-in default (1).
            "max_servers":        0,
            # How long a server may sit idle before it is stopped, e.g.
            # "5m". Empty uses the built-in default.
            "idle_timeout":       "",
            # How long to wait for a server to become ready, e.g. "120s".
            # Empty uses the built-in default.
            "startup_timeout":    "",
            # Extra arguments appended verbatim to the llama-server command.
            "extra_args":         [],
            # Sampler chain. Leaving any value at zero inherits the
            # llama-server upstream default. Keys mirror SamplerParams
            # exactly.
            "sampling": {
                "seed":            0xFFFFFFFF,
                "temperature":     0.8,
                "top_k":           40,
                "top_p":           0.95,
                "min_p":           0.05,
                "repeat_penalty":  1.0,
                "repeat_last_n":   64,
                "freq_penalty":    0,
                "presence_penalty":0,
                "typical_p":       0,
                "top_n_sigma":     0,
                "mirostat":        0,
                "mirostat_tau":    0,
                "mirostat_eta":    0,
                "dynatemp_range":  0,
                "dynatemp_exponent": 0,
                "xtc_probability": 0,
                "xtc_threshold":   0,
                "dry_multiplier":  0,
                "dry_base":        0,
                "dry_allowed_length": 0,
                "dry_penalty_last_n": 0,
            },
        },
    },
    "search": {
        # Off, `searchregex` reads every file instead of using its index.
        # Independent of semantic and symbol indexing.
        "regex_enabled":       True,
        # Index the workspace symbols: the definitions `searchfunc`,
        # `searchvar` and `searchtype` list, and the qualified names `lsp`
        # commands and the agent look up. Off, those parse every file.
        "symbols_enabled":     True,
        # Build the semantic index `searchsemantic` searches.
        # Off by default; independent of regexp indexing. Meaning search
        # needs llama-server and the model below, which `searchsemantic`
        # offers to install on first use. Restart Rune after changing.
        "semantic_enabled":    False,
        # The local embedding model that encodes code and queries.
        "model":               "huggingface.co/ggml-org/embeddinggemma-2-GGUF:Q8_0",
        # Characters a stretch of code holds at most (whole lines).
        "code_stretch":        1800,
        # Workspace-relative folders never read, besides what git ignores.
        "excluded_folders":    [],
        # File extensions never read, e.g. ["sql", "csv"].
        "excluded_extensions": [],
        # How long the embedding model and the vectors stay in memory
        # after the last search, e.g. "2m". Empty uses the built-in
        # default.
        "idle_timeout":        "",
        # The fuzzy finders of `searchfile`, `searchtext` and `searchast`.
        # `command` lists the candidates with a program instead of the
        # built-in scan, e.g. `rg -l ""` for files; `history_key` recalls
        # the previous searches; `algo` is fuzzy, contains or equal.
        "file": {
            "case_sensitive":     True,
            "algo":               "fuzzy",
            "history_key":        "<m-p>",
            "history":            50000,
            "element_attr":       attr(fg = "default", bg = "default", flags = ["dim"]),
            "matched_text_attr":  attr(fg = "blue", bg = "default", flags = ["bold"]),
            "count_attr":         attr(fg = "default", bg = "default"),
            "focus_element_attr": attr(fg = "purple", bg = "default"),
        },
        "text": {
            "case_sensitive":     True,
            "algo":               "fuzzy",
            "history_key":        "<m-\\\\>",
            "history":            2000,
            "element_attr":       attr(fg = "default", bg = "default", flags = ["dim"]),
            "matched_text_attr":  attr(fg = "blue", bg = "default", flags = ["bold"]),
            "count_attr":         attr(fg = "default", bg = "default"),
            "focus_element_attr": attr(fg = "purple", bg = "default"),
        },
        "ast": {
            "case_sensitive": True,
            "algo":           "fuzzy",
        },
    },
    "console": {
        "max_history": 2000,
        # Open the companion console's input line in insert mode when the
        # editor is modal (vi). Set to False to start in normal mode.
        # Ignored in modeless mode, which has no normal mode.
        "modal_start_insert": True,
        # Prefix shown on the companion console's input line. Defaults
        # to "> " when empty.
        "prompt": "rune> ",
    },
    "animations": {
        # See the Animations guide for each animation and the shaders
        # they can play.
        #
        # Plays while a workspace is being installed
        # (addWorkspace). The default gray-fade desaturates the
        # screen to signal the IDE is busy.
        "loading_workspace": True,
        # Plays over a small card in the middle of the window while
        # diffview fetches a pull request or reads a large diff. "frames"
        # is an ASCII animation next to the message: a string of
        # characters, a frame each, or a list of frames, which can have
        # several lines. "shader" is one of blaze, burn, inferno, pulse or
        # shine, or the path of a .kage file, and takes the settings of
        # active_content_tab below. See "While a review loads" in the
        # Animations guide.
        "loading_diffview": {
            "enabled": True,
            "frames":  "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏",
            "shader":  "shine",
            "fps":     15,
            "loop":    "1600ms",
            "shine": {
                "color":      "#ffffff",
                "intensity":  0.6,
                "band_width": 0.5,
                "direction":  "left_to_right",
            },
        },
        # While a tab waits for its extension the GUI flies through stars.
        # A terminal shines over the text instead. Set "shader" to warp,
        # water, a cell effect from active_content_tab
        # below, or the path of a .kage file. See "While a tab waits for
        # its extension" in the Animations guide.
        "pending_tab": {
            "enabled": True,
            "shader":  "shine" if tui else "warp",
            "fps":     15 if tui else 30,
            "loop":    "1600ms" if tui else "4s",
            # GUI only, after the waiting animation played. An empty shader
            # pairs arrival with warp only. Set it explicitly for other
            # effects, or set reveal to False for an instant switch.
            "reveal": {
                "enabled":  True,
                "shader":   "",
                #"shader":  "arrival",  # or the path of a .kage file
                "duration": "400ms",
                "fps":      60,
            },
            "shine": {
                "color":      "#ffffff",
                "intensity":  0.6,
                "band_width": 0.5,
                "direction":  "left_to_right",
            },
        },
        # Plays the intro of the built-in logo when Rune starts. Your own
        # wallpapers have no intro.
        "intro": True,
        # Plays when a workspace finishes opening.
        # "shader" is any shader of :shaderrun. The reveals uncover the
        # workspace from the screen it takes over: burn, beams,
        # binaryPath, decrypt, expand, matrix, middleOut, pour, print,
        # rain and slide. By default, the GUI plays a shockwave from the
        # center, and a terminal burn.
        "open_workspace": {
            "enabled":  True,
            #"shader":   "burn",
            #"duration": "1s",
        },
        # Plays a radar sweep round the command prompt frame
        # while it's open. Set to False to suppress the effect.
        "command_prompt": {
            "enabled":  True,
            "color":    "red",
            "angular_width": 0.33,
            "cycles": 1,
        },
        # Plays over the window for "duration" each time the cursor jumps
        # (GUI only). Off unlike the others. "shader" is
        # the path of a .kage file written in Kage, Ebitengine's shading
        # language ($VARS are expanded); empty plays the built-in flame
        # trail. The shader reads the window, returns its final colors and
        # decides how far a jump is; see "Cursor effect" in the Animations
        # guide.
        "cursor": {
            "enabled":  False,
            "shader":   "",
            "duration": "250ms",
        },
        # Plays over content tabs whose program reports it is working.
        # "shader" is one of blaze, burn, inferno, pulse or shine.
        # Settings for one shader go under a key named after it;
        # see "Over working tabs" in the Animations guide.
        "active_content_tab": {
            "enabled": True,
            "shader":  "shine",
            "fps":     10,
            "loop":    "2400ms",
            "blaze": {
                "animate_background": False,
                "color":              "#ff0000",
                "swap_red_blue":      False,
            },
            "burn": {
                "animate_background": False,
                "gradient": [
                    "#ffffff", "#fff75d", "#fe650d", "#8a003c", "#510100",
                ],
                "duration":           0.15,
                "seed":               1,
                "origin":             None,  # a random character
            },
            "inferno": {
                "animate_background": False,
                "color":              "#ff0000",
                "swap_red_blue":      False,
            },
            "pulse": {
                "color":     "#ffffff",
                "intensity": 0.25,
            },
            "shine": {
                "color":      "#ffffff",
                "intensity":  0.3,
                "band_width": 0.75,
                "direction":  "bottom_left_to_top_right",
            },
        },
        # Plays over workspace tabs that own an active content tab. The
        # green shine makes the tab read as turning green as progress fills.
        "active_workspace_tab": {
            "enabled": True,
            "shader":  "shine",
            "fps":     10,
            "loop":    "2400ms",
            "blaze": {
                "animate_background": False,
                "color":              "#ff0000",
                "swap_red_blue":      False,
            },
            "burn": {
                "animate_background": False,
                "gradient": [
                    "#ffffff", "#fff75d", "#fe650d", "#8a003c", "#510100",
                ],
                "duration":           0.15,
                "seed":               1,
                "origin":             None,  # a random character
            },
            "inferno": {
                "animate_background": False,
                "color":              "#ff0000",
                "swap_red_blue":      False,
            },
            "pulse": {
                "color":     "#ffffff",
                "intensity": 0.25,
            },
            "shine": {
                "color":      "green",
                "intensity":  0.8,
                "band_width": 0.4,
                "direction":  "bottom_left_to_top_right",
            },
        },
        # Plays once Rune has had no key, mouse or paste input for
        # "idle_timeout". Each time it starts it plays the next of
        # "shaders", taking turns through the list. The shader plays a pass
        # of "duration" at a time through "time_shader", over and over.
        "screensaver": {
            "enabled":      True,
            "idle_timeout": "10m",
            "shaders":      ["thunderstorm", "vhsTape"],
            "duration":     "15s",
            # one of loop, ping_pong, reverse, accelerate, decelerate or boomerang
            "time_shader":  "loop",
            "fps":          30,
        },
    },
    # Self-upgrade configuration. Rune polls a public manifest endpoint
    # to discover new releases and prompts before installing them.
    "upgrade": {
        # When True, Rune periodically checks for a newer release and
        # prompts to install it. Set to False to opt out — the
        # `:upgrade` command continues to work either way.
        "auto_check_enabled": True,
        # How often the background check runs. Accepts any Go duration
        # string (e.g. "12h", "168h").
        "check_period":       "24h",
        # Release channel. Reserved for future use; only "stable" is
        # currently honoured.
        "channel":            "stable",
    },
    "gui": {
        # Font size in points. When unset, Rune picks a DPI-aware default
        # (larger on low-DPI displays). The guifontsize command and the
        # <m-=> / <m--> bindings adjust it at runtime.
        # "font_size":          13,
        # Add or remove pixels from the font's default column width.
        "column_width_offset": -1,
        # Add or remove pixels from the font's default line height.
        "line_height_offset":   0,
        # Number of lines scrolled per unit of mouse-wheel movement. Higher
        # values scroll faster; fractional deltas from high-resolution devices
        # such as trackpads are accumulated so smooth scrolling is scaled too.
        "scroll_multiplier":    3,
        # How many times a second the window is drawn at most. Keys and other
        # input are handled as they come regardless. Raise it to 120 for
        # smoother scrolling and animations on a 120 Hz display, at the cost
        # of more CPU. Applied at startup.
        "max_fps":              60,
        # Pick a theme by name; see the `guithemecolors` command for the full list.
        "default_theme":        "romero",
        # Enables or disables transparent-window rendering, effectively
        # enabling or disabling the guiopacity command.
        "enable_transparent_window": True,
        # Initial window opacity when transparent rendering is enabled.
        "window_opacity":       {"fg": 1, "bg": 1},
        # Initial background blur when transparent rendering is enabled and
        # the background opacity is not 1.
        "window_blur_radius":   100,
        # Enable or disable font ligatures for sequences like => and ->.
        "ligatures":            False,
        # Volume of the GUI's sounds, from 0 (mute) to 1. The guivolume
        # command changes it for the current session.
        "sound_volume":         1,
        # Image shown as the window icon on Linux and as the Dock and
        # Cmd-Tab icon on macOS while Rune runs: a GIF, JPEG, PNG or WebP
        # file, ideally square and at least 256 pixels wide. ~ and $VARS
        # expand. A save applies it; `configreload` and `runectl screenshot`
        # also read the file again.
        # "app_icon":           "~/.config/rune/icon.png",
        # Themes available to `default_theme` and the `guithemecolors` command.
        "themes":               GUI_THEMES,
        # Remap physical keys before they reach the editor (GUI only). Both
        # sides use the same syntax as command key bindings (see the
        # `key-mapping` docs). This is useful for keys the OS swallows or that
        # the input layer otherwise drops, such as CapsLock. Example: treat
        # CapsLock as Escape. Keys like <capslock>, <numlock>, <scrolllock>
        # and <menu> never act on their own — they only do something when
        # remapped here.
        "key_mapping": {
        #     "<capslock>": "<esc>",
        },
        # Buttons of the quick menu, the vertical bar of buttons floating
        # over the right edge of the window. Order is top to bottom, and an
        # empty list removes the bar along with the column it reserves.
        #   title   — hover tooltip.
        #   command — any Rune command line, as a space-separated string or
        #             a list of words. It also identifies the button, so it
        #             must be unique across the menu.
        #   sprite  — the button's images, as builtin://quickmenu/, file:// or http(s) URIs:
        #             {"idle": uri, "hover": uri, "pressed": uri}. hover
        #             defaults to idle and pressed to hover.
        "quick_menu": [
            quick_menu_button("command", "Command Prompt", "echo {prompt}"),
            quick_menu_button("project", "Open Project", "workspaceopen"),
            quick_menu_button("explorer", "File Explorer", "fexplorer"),
            quick_menu_button("terminal", "New Terminal", "terminalnewtab"),
            quick_menu_button("split-left", "Split Left", "windownew left"),
            quick_menu_button("split-right", "Split Right", "windownew right"),
            quick_menu_button("split-up", "Split Up", "windownew up"),
            quick_menu_button("split-down", "Split Down", "windownew down"),
            quick_menu_button("maximize", "Toggle Maximize", "windowtogglemaximize"),
            quick_menu_button("worktree", "New Worktree", "echo {prompt}worktreenew<space>"),
            quick_menu_button("agent", "Agent", "agent"),
            quick_menu_button("find-file", "Find File", "searchfile"),
            quick_menu_button("find-text", "Find in Files", "searchtext"),
            quick_menu_button("definition", "Find Definition", "echo {prompt}lsp<space>definition<space>"),
            quick_menu_button("console", "Console", "console help"),
            quick_menu_button("settings", "Settings", "config"),
            quick_menu_button("help", "Rune Help", "help"),
        ],
        # The sounds the quick menu plays: "hover" when the pointer moves onto a button and "click"
        # when one is clicked. Each is a name from `sounds`, or "" for none.
        "quick_menu_sounds": {
            "hover": "",
            "click": "",
        },
    },
    "editor": {
        # Editor mode and exo settings are not configured here. The
        # bootstrap flow writes an editor preset with the user's choice
        # ("vim", "helix", "standard", "emacs", or "exo" with a preset).
        # Without an editor preset, Rune defaults to vim as configured
        # below.
        # Enable or disable syntax-driven indentation.
        "autoindent": True,
        # Auto-pair quotes, brackets, and braces while editing. Explicitly off
        # for vim mode by default; the standard override enables it.
        "auto_pair":  False,
        # Auto-save dirty buffers after a brief idle period. Off by default;
        # set to True to flush file tabs ~2s after the last edit.
        "auto_save":  False,
        "tabspaces": 4,
        # Where swap files are kept.
        #
        #   True   (default) keep them together under swap/ in the data
        #          directory (--datadir). Each entry is named after the
        #          edited file's full path, with "+" for the separators, so
        #          files with the same name never collide. Nothing is
        #          written next to the file, so no .gitignore entry is
        #          needed and files in read-only directories stay editable.
        #   False  keep the swap next to the edited file, as ".<name>.rswp".
        #          Visible to git; needs write permission on the file's
        #          directory.
        #
        # The data directory is resolved per file, on the host that owns it,
        # so a remote workspace keeps its swaps on the remote machine. Files
        # on a host with no data directory of its own keep the swap next to
        # them, as with False.
        "swap_dir": True,
        # Maximum buffer size (in bytes) for which Rune installs a syntax
        # tree on tab open. Files larger than this skip syntax parsing to
        # avoid freezing the editor inside the tree-sitter parser on
        # large log files and other big blobs. Set to 0 to disable the
        # guard and always parse.
        "max_size_for_syntax": 1048576,
        # Settings for the vim editor. Configs may also spell this section
        # "modal", its name before editor.mode "modal" became "vim"; where
        # both set a key, "vim" wins.
        "vim": {
            # Default text attributes.
            "attr":        attr(fg = "default", bg = "default"),
            "message_bar": {
                # Base attributes of the message bar and the search prompt.
                "attr":   attr(fg = "default", bg = "gray"),
                # Layout of the superimposed message bar shown while
                # searching. The Message component supports the same styling
                # operators as status-bar components.
                "layout": '░▒▓█ {{ .Message | fg "white" }} ',
            },
            # Search result attributes.
            "search_attr": attr(fg = "grey", bg = "yellow"),
        },
        "helix": {
            # Default text attributes.
            "attr":        attr(fg = "default", bg = "default"),
            "message_bar": {
                # Base attributes of the message bar and the search prompt.
                "attr":   attr(fg = "default", bg = "gray"),
                # Layout of the superimposed message bar shown while
                # searching. The Message component supports the same styling
                # operators as status-bar components.
                "layout": '░▒▓█ {{ .Message | fg "white" }} ',
            },
            # Search result attributes.
            "search_attr": attr(fg = "grey", bg = "yellow"),
        },
        "standard": {
            # Default text attributes.
            "attr":        attr(fg = "default", bg = "default"),
            # Search result attributes.
            "search_attr": attr(fg = "grey", bg = "yellow"),
            "search": {
                "find_key":          "<m-f>",
                "replace_key":       "<m-r>",
                "attr":              attr(fg = "default", bg = "default"),
                "input_attr":        attr(fg = "default", bg = "default"),
                "placeholder_attr":  attr(fg = "gray", bg = "default"),
                "frame_attr":        attr(fg = "gray", bg = "default"),
                "focus_frame_attr":  attr(fg = "silver", bg = "default"),
                "button_attr":       attr(fg = "default", bg = "gray"),
                "button_hover_attr": attr(fg = "default", bg = "blue"),
                "match_attr":        attr(fg = "grey", bg = "yellow"),
                "current_match_attr": attr(fg = "default", bg = "default"),
            },
        },
        "emacs": {
            # Default text attributes.
            "attr":        attr(fg = "default", bg = "default"),
            "message_bar": {
                # Base attributes of the echo area and of the transient mode
                # label (ISEARCH, QUERY, ...) shown in the status bar.
                "attr":   attr(fg = "default", bg = "gray"),
                # Layout of the overlaid Emacs echo area. The Message
                # component supports the same styling operators as status-bar
                # components.
                "layout": '░▒▓█ {{ .Message | fg "white" }} ',
            },
            # Search result attributes.
            "search_attr": attr(fg = "grey", bg = "yellow"),
        },
        # External editor configuration, only consulted when mode == "exo".
        #
        # `command` is the argv template Rune executes inside a vte to open a
        # file. Available substitutions:
        #   {file}  absolute path to the file to open (always required)
        #   {line}  1-based line number for the initial cursor
        #   {col}   1-based column number for the initial cursor
        #
        # `goto` is a Rune key sequence (handler.ParseSequence syntax) that,
        # when injected into the vte, makes the editor place its cursor at
        # {line}/{col}. The same {line}/{col} substitutions are recognised
        # inside the sequence string. Leave empty to disable :goto / mouse
        # click-to-line for this editor.
        #
        # Examples (uncomment one or write your own):
        #
        # Vim / Neovim
        #   "command": 'vim "+call cursor({line}, {col})" {file}',
        #   "goto":    "<esc>:{line}<enter>{col}|",
        #
        # Neovim
        #   "command": 'nvim "+call cursor({line}, {col})" {file}',
        #   "goto":    "<esc>:{line}<enter>{col}|",
        #
        # Helix
        #   "command": "hx {file}:{line}:{col}",
        #   "goto":    "<esc>:goto<space>{line}<enter>",
        #
        # Kakoune
        #   "command": "kak {file} +{line}:{col}",
        #   "goto":    "<esc>:edit<space>-existing<space>{file}<space>{line}<space>{col}<enter>",
        #
        # Micro
        #   "command": "micro {file}:{line}:{col}",
        #   "goto":    "<c-l>{line}:{col}<enter>",
        #
        # Emacs (no window system)
        #   "command": "emacs -nw +{line}:{col} {file}",
        #   "goto":    "<a-x>goto-line<enter>{line}<enter>",
        #
        # Nano
        #   "command": "nano +{line},{col} {file}",
        #   "goto":    "<c-_>{line},{col}<enter>",
        "exo": {
            "command": 'vim "+call cursor({line}, {col})" {file}',
            "goto":    "<esc>:{line}<enter>{col}|",
            # Rune-native editor used to serve URIs the external editor
            # cannot meaningfully edit (memory:// pseudo-URIs such as
            # the file explorer's tab). Valid values are "vim", "helix",
            # "standard", or "emacs". "modal" and "modeless" remain deprecated
            # aliases for "vim" and "standard".
            "fallback": "vim",
            # Experimental. When True, Rune overlays its own location-list
            # attributes (syntax highlights, LSP diagnostics, debugger variables)
            # on top of the external editor's output. Set to False to
            # keep the external editor's native highlights untouched.
            "experimental_highlights": False,
        },
        "indents": {
            "chatito": "spaces",
            "nim": "spaces",
            "yaml": "spaces",
        },
        # Used to determine the max columns to allow in text wrapping operations
        "ruler": 90,
        # Syntax highlight overrides. Any omitted key inherits the default
        # highlight attributes provided by the active language/parser.
        # Capture names fall back to their dotted prefix, so "keyword.function"
        # inherits "keyword" unless it is given its own entry here.
        "highlights": {
            "function":             attr(fg = "default"),
            "function.builtin":     attr(fg = "yellow"),
            "function.method":      attr(fg = "default"),
            "type":                 attr(fg = "default"),
            "property":             attr(fg = "default"),
            "variable":             attr(fg = "default"),
            "operator":             attr(fg = "default"),
            "keyword":              attr(fg = "yellow"),
            "string":               attr(fg = "magenta"),
            "escape":               attr(fg = "default"),
            "number":               attr(fg = "red"),
            "boolean":              attr(fg = "red"),
            "constant.builtin":     attr(fg = "default"),
            "comment":              attr(fg = "blue"),
            "tag":                  attr(fg = "cyan"),
            "tag.delimiter":        attr(fg = "default"),
            "attribute":            attr(fg = "cyan"),
            "markup.heading":       attr(fg = "yellow", flags = "bold"),
            "markup.raw":           attr(fg = "magenta"),
            "markup.raw.delimiter": attr(fg = "yellow"),
            "markup.link":          attr(fg = "cyan", flags = "underline"),
            "markup.link.url":      attr(fg = "cyan", flags = "underline"),
            "markup.link.label":    attr(fg = "yellow", flags = "underline"),
            "markup.link.text":     attr(fg = "cyan", flags = "underline"),
            "markup.list":          attr(fg = "yellow", flags = "bold"),
            "markup.quote":         attr(fg = "blue", flags = "italic"),
            "markup.strong":        attr(fg = "yellow", flags = "bold"),
            "markup.italic":        attr(fg = "yellow", flags = "italic"),
            "markup.strikethrough": attr(fg = "blue", flags = "strikethrough"),
            "markup.underline":     attr(fg = "yellow", flags = "underline"),
            "markup.math":          attr(fg = "magenta"),
            "text.title":           attr(fg = "yellow", flags = "bold"),
            "text.literal":         attr(fg = "magenta"),
            "text.uri":             attr(fg = "cyan", flags = "underline"),
            "text.reference":       attr(fg = "yellow", flags = "underline"),
            "text.emphasis":        attr(fg = "yellow", flags = "italic"),
            "text.strong":          attr(fg = "yellow", flags = "bold"),
        },
        # status_bar configures the editor's bottom status bar.
        "status_bar": {
            # Whether the editor renders the status bar at all.
            "enabled": True,
            # Layout of the status bar. Available components include:
            # Status, Filepath, GitShortRef, GitDiffAdd, GitDiffDel,
            # ShiftRight, CursorColumn, CursorLine, TotalLines, Language,
            # and Image.
            # Pipe operators support bg, fg, bold, italic, underline,
            # reverse, and dim.
            #
            # Image draws a picture centered on the cell where it sits in
            # the bar (an even side lands half a cell left or up), cut off
            # outside the editor and its bar unless it overflows. It
            # requires src, a file:// or http(s):// URI, and takes:
            #   width           cells, or a percentage of the bar such as
            #                   "100%" (2)
            #   height          rows (1)
            #   reserve         cells it takes up in the bar (the width in
            #                   cells, or 0 for a percentage)
            #   x_offset        cells to move it right, negative for left, or
            #                   a percentage of the bar such as "50%" (0)
            #   y_offset        rows to move it down, negative for up (0)
            #   x_pixel_offset  device pixels to move it further right,
            #                   negative for left, to align it to the pixel (0)
            #   y_pixel_offset  device pixels to move it further down,
            #                   negative for up (0)
            #   fit             "contain" keeps the aspect ratio, "fill"
            #                   stretches
            #   z_index         stacking, as in kitty (0): 0 or more over the
            #                   text, negative under it, under -1073741824
            #                   also under the backgrounds; the higher one is
            #                   on top where images overlap, the later one in
            #                   the layout on ties
            #   overflow        extends it over the windows, frames and bars
            #                   around the editor; floating windows still
            #                   cover it
            #   alt             drawn over the text when the image can't be
            #                   shown ("" for nothing); pixel offsets don't
            #                   move it
            #   ttl             how long a download is reused ("24h")
            # A badge nudged 3 pixels up:
            #   {{ .Image | src "file:///path/to/logo.png" | width 2 | x_offset 1 | y_pixel_offset -3 }}
            # A HUD, first in the layout:
            #   {{ .Image | src "https://example.com/hud.png" | width "100%" | x_offset "50%" | fit "fill" | z_index -1 | alt "" }}
            "layout": ' {{ .Status | bg "red" | fg "white" | bold }} █▓▒░  {{ .Filepath | fg "white" }}  {{ .GitShortRef | fg "white" }}   {{ .GitDiffAdd | fg "green" }}   {{ .GitDiffDel | fg "red" }} {{ .ShiftRight }} {{ .CursorColumn | fg "white" }}:{{ .CursorLine | fg "white" }}  {{ .TotalLines | fg "white" }} lines  ░▒▓█ {{ .Language | bold | fg "white" | bg "red"}} ',
            # Default background attributes when the layout does not override
            # them explicitly.
            "background_attr":         attr(bg = "gray"),
            # Error color used for status-bar messages.
            "foreground_error_attr":   attr(fg = "yellow"),
            # The focused editor's bar while more than one window is open:
            # "layout", "background_attr" and "foreground_error_attr" laid
            # over the keys above, to match browser.window_manager's
            # focus_background_attr.
            # "focus": {
            #     "background_attr": attr(bg = "#262b38"),
            # },
        },
        # aux_bar configures the vertical bar shown to the left of file tabs.
        "aux_bar": {
            # Whether the editor renders the auxiliary bar at all.
            "enabled":           True,
            # Enable or disable rendering fold marks.
            "folds":             True,
            # Git mode: bar | inline | all | disabled.
            "git":               "inline",
            "icons":             True,
            # Line-number mode: disabled | absolute | relative.
            "lines":             "absolute",
            # Whether to highlight the cursor position in the bar.
            "highlight_cursor":  True,
            "git_del_inline_attr":    attr(fg = "maroon", flags = "bold"),
            "git_add_inline_attr":    attr(fg = "green", flags = "bold"),
            "git_del_locations_attr": attr(bg = "maroon", flags = "dim"),
            "git_add_locations_attr": attr(bg = "green", flags = "dim"),
            "line_number_attr":       attr(fg = "gray", bg = "default"),
            "highlight_cursor_attr":  attr(fg = "white", bg = "gray", flags = "bold"),
        },
        # Whether certain language-specific folds start hidden when a file is
        # opened.
        "initial_folds": True,
        # file_explorer configures the :fexplorer tree view. Indent
        # and icon attributes default to gray so the guides and glyphs
        # recede visually behind file names.
        "file_explorer": {
            "indent_attr": attr(fg = "gray"),
            "icon_attr":   attr(fg = "gray"),
            # When True, the explorer refuses edits and writes; browsing,
            # expanding and opening files still work.
            "read_only":   False,
            # Key that leaves read_only for the rest of the visit.
            "edit_key":    "<shift-esc>",
            # Width the split falls back to when the tree renders nothing,
            # so an empty or fully ignored workspace stays usable.
            "min_width":   24,
            # Bottom row naming the next action available in the current
            # mode, styled by hint_attr.
            "hint":        True,
            "hint_attr":   attr(fg = "gray"),
        },
        # eof_hatch configures the faint diagonal stripes drawn over the rows
        # past the end of a file, in the GUI only.
        "eof_hatch": {
            # Named or hex color, drawn at low opacity.
            "color":  "silver",
            # Distance between stripes, in line heights.
            "period": 0.5,
        },
    },
    # diffview configures the code review layout that `diffview` opens: a
    # toolbar, a tree of the changed files and one diff pane (unified) or
    # two (split).
    "diffview": {
        # Width of the tree of changed files.
        "tree_width":          32,
        # Layout the review opens with: unified | split.
        "view":                "unified",
        # Unmodified lines shown around each change; the rest fold into an
        # "N unmodified lines" row that expands on click or <enter>.
        "context_lines":       3,
        # Tint added and deleted lines.
        "backgrounds":         True,
        "line_numbers":        True,
        "word_wrap":           False,
        # Gutter mark of changed lines: bars | signs | none.
        "indicator":           "bars",
        # Changed lines above which every file starts collapsed.
        "collapse_threshold":  5000,
        # Files larger than this many bytes show a notice instead of a diff.
        "max_file_bytes":      2097152,
        # Files larger than this many bytes are not syntax highlighted.
        "max_highlight_bytes": 524288,
        # Git remote whose code host the toolbar's code host button opens,
        # and whose pull requests `diffview #12` and `diffview !12` review.
        "remote":              "origin",
        # Where pull requests of repositories that no workspace holds are
        # cloned, as host/owner/repo under it.
        "clone_dir":           "$RUNE_DATADIR/repos",
        # Reload a review of the working tree when a file is saved.
        "auto_refresh":        True,
        # Keys pressed in a diff pane or in the tree, bound to diffview
        # subcommands. The panes are read-only editors of your editor
        # mode, so every other key keeps its meaning: motions such as gg
        # and G move, and commands such as `lsp definition` run on the
        # file and line under the cursor. With vim or helix, a binding
        # only takes a key while the editor is ready for a command, so
        # the keys a command waits for, such as the o of fo, reach it.
        "key_bindings": {
            "]c": "next hunk",
            "[c": "prev hunk",
            "]f": "next file",
            "[f": "prev file",
            "]m": "next comment",
            "[m": "prev comment",
            # Comment on the line under the cursor, or on the lines the
            # selection covers; on a comment, edit it. While a visual
            # selection of vim is active, this is the only binding that
            # takes its keys. The standard and emacs editors show it in
            # the tree; in vim and helix, insert mode comments too.
            "c":  "comment",
            "C":  "comment file",
            "o":  "toggle",
            "s":  "view toggle",
            "q":  "close",
            # The fold keys of vim, each file being a fold.
            "zo": "expand",
            "zc": "collapse",
            "za": "toggle",
            "zO": "expand all",
            "zR": "expand all",
            "zC": "collapse all",
            "zM": "collapse all",
        },
        # Colors default to the named colors, so the color theme sets
        # them. The toolbar and the settings panel draw their buttons as
        # the prompts do (browser.prompt), and the rows after the last
        # line of a pane carry the editor's eof hatch.
        "text_attr":          attr(),
        "header_attr":        attr(bg = "gray", flags = "bold"),
        "gap_attr":           attr(fg = "silver", bg = "navy"),
        "notice_attr":        attr(fg = "silver", flags = "italic"),
        "number_attr":        attr(fg = "gray"),
        # Backgrounds of added and deleted lines, under the syntax colors.
        # A named color keeps 40% of the theme's value and takes the rest
        # from the theme's background; a hex color is used as it is.
        "add_attr":           attr(bg = "green"),
        "del_attr":           attr(bg = "maroon"),
        # The changed words within a line.
        "add_emphasis_attr":  attr(fg = "black", bg = "lime"),
        "del_emphasis_attr":  attr(fg = "white", bg = "red"),
        # Gutter mark and line number of added and deleted lines.
        "add_marker_attr":    attr(fg = "green"),
        "del_marker_attr":    attr(fg = "red"),
        # File names by status, in the tree and the file headers.
        "added_attr":         attr(fg = "green"),
        "deleted_attr":       attr(fg = "red"),
        "modified_attr":      attr(fg = "yellow"),
        "renamed_attr":       attr(fg = "blue"),
        # Secondary text, such as the labels of the tree's totals.
        "muted_attr":         attr(fg = "silver"),
        # Review comments: the rows of a comment, the bar left of them,
        # its first row ("You · line 41"), the label of a comment whose
        # lines changed since, and the count of comments in the tree.
        "comment_attr":          attr(bg = "black"),
        "comment_border_attr":   attr(fg = "yellow"),
        "comment_header_attr":   attr(fg = "yellow", flags = "bold"),
        "comment_outdated_attr": attr(fg = "silver", flags = "italic"),
        "comment_badge_attr":    attr(fg = "yellow"),
    },
    # This maps extension ID to extension configuration.
    # New extensions are added when installed via the shell's
    # command pkg install.
    "extensions": {},
    # Extension and plugin permission authorizer.
    "authorizer": {
        # Automatically grant non-command permission requests from extensions
        # and plugins. Persisted decisions still apply.
        "auto_authorize_extensions": True,
        # Who decides the workspace commands of extensions that no saved
        # decision covers: "model" lets the authorizer model allow a shell
        # command once and asks the user otherwise, "prompt" asks the user,
        # and "off" runs those of verified publishers without asking.
        # Plugins always ask.
        "mode": "model",
    },
    "updates": {
        # Automatically install language packages on demand. When False,
        # Rune prompts before installing a missing package. First-run
        # onboarding installs without prompting regardless of this setting.
        "auto_install": False,
    },
    # Anonymous usage telemetry. See the Telemetry page in the Rune docs for
    # the full list of what is reported.
    "telemetry": {
        # Report anonymous usage and system information. When False, Rune
        # sends nothing and never creates an install identifier.
        "enabled": True,
    },
    # Interactive tutorials. Each entry maps a `:tutorial start <name>` to
    # the path of a Starlark file that calls `tutorial(...)` with a
    # list of `step(...)` entries. Empty by default — extensions and
    # user overlays add their own.
    "tutorials": {},
    # Named sounds, referenced by name from other settings such as
    # terminal.bell. Each entry maps a name to a WAV, MP3 or Ogg Vorbis
    # file, to another sound's name, or to "" to silence it. The built-in
    # "error", "warning", "info" and "success" sounds can be overridden the
    # same way. Paths may reference environment variables. Run
    # `guisound <name>` to hear a sound.
    "sounds": {
    #     "ding":    "$HOME/sounds/ding.wav",
    #     "warning": "ding",
    #     "info":    "",
    },
    # Configuration for the command prompt.
    "command": {
        # Key that opens the command prompt.
        "key":          ":",
        # Key that toggles between command list and history in the prompt.
        "history_key":  "<m-r>",
        # Maximum number of commands stored in history.
        "max_history":  20000,
        # Aliases layer on top of the built-ins.
        "aliases":      {
            "e":              {"command": "edit", "completer": "files"},
            "w":              "write",
            "save":           "write",
            # `upgrade` lives in the console so the manifest check and
            # the install can stream progress; keep the short prompt
            # entry pointing at it.
            "upgrade":        "console upgrade",
            "sed":            "!! gsed -i $1 $FILE",
            "gitnextchange":  "jumptolocation next gitchange",
            "gitprevchange":  "jumptolocation previous gitchange",
            "lspnextdiagnostic": "jumptolocation next lsp-diagnostics",
            "lspprevdiagnostic": "jumptolocation previous lsp-diagnostics",
            # locationpicker re-shell-quotes each token before
            # handing the joined command to $SHELL -c, so alias
            # bodies do not need to add extra single/double
            # quoting for values that survive Layer 1 prompt
            # tokenisation as a single token (no embedded
            # whitespace).
            "grep":           "locationpicker grep -n -R $1",
            "todogrep":       "locationpicker grep -n -R -E (TODO|FIXME)",
            # ERE, not BRE: with `\|` alternation, Apple's git drops
            # the `^=======$` branch while GNU's keeps it, so the same
            # alias listed different markers per platform.
            "conflicts":      "locationpicker git grep -n --column -E '^(<<<<<<<|=======$|>>>>>>>)'",
            "gitgrep":        "locationpicker git grep -n --column -- $1",
            # gitchanges: present every changed hunk (working tree
            # vs HEAD) as a `path:line:1:hunk` location. The awk
            # script reads `git diff -U0` from a sub-pipe and
            # extracts the post-image start line of each `@@` hunk
            # header. -U0 keeps each hunk anchored to a single
            # changed line so the picker entry points directly at
            # the edit. Single-quoting protects the awk body from
            # Layer 1 prompt tokenisation; locationpicker then
            # re-shell-quotes it so the whole script reaches awk
            # as one argv element.
            "gitchanges":     "locationpicker awk 'BEGIN { cmd = \"git diff HEAD --no-color -U0\"; while ((cmd | getline line) > 0) { if (substr(line, 1, 6) == \"+++ b/\") f = substr(line, 7); else if (substr(line, 1, 2) == \"@@\") { match(line, /[+][0-9]+/); print f \":\" substr(line, RSTART+1, RLENGTH-1) \":1:\" line } } }'",
            "gitblame":       "! git blame $FILE",
            "gitdiff":        "! git diff",
            "shadercancel":   "shaderrun nop 500ms",
            "tabnew":         "echo {prompt}edit<space>",
            "tabsearch":      "echo {prompt}tabfocus<space>",
            "workspacesearch":"echo {prompt}workspacefocus<space>",
            "worktreenew": [
                '!! ROOT=$(git rev-parse --git-common-dir) && ROOT=$(cd "$ROOT/.." && pwd) || exit 1',
                '!! ROOT_HASH=$(printf %s "$ROOT" | (sha256sum 2>/dev/null || shasum -a 256) | cut -c1-4)',
                '!! ROOT_NAME=${ROOT##*/}',
                '!! WORKTREE=$RUNE_DATADIR/worktrees/$ROOT_NAME-$ROOT_HASH/$1',
                '!! git worktree add "$WORKTREE" -b $1',
                'workspaceopen $WORKTREE',
                'workspaceready workspacerename $1',
            ],
            "worktreeopen": {
                "command": [
                    '!! ROOT=$(git rev-parse --git-common-dir) && ROOT=$(cd "$ROOT/.." && pwd) || exit 1',
                    '!! ROOT_HASH=$(printf %s "$ROOT" | (sha256sum 2>/dev/null || shasum -a 256) | cut -c1-4)',
                    '!! ROOT_NAME=${ROOT##*/}',
                    '!! WORKTREE=$RUNE_DATADIR/worktrees/$ROOT_NAME-$ROOT_HASH/$1',
                    "workspaceopen $WORKTREE",
                    "workspaceready workspacerename $1",
                    "workspaceready shaderrun shine 600ms",
                ],
                "completer": "! $SHELL -c 'git worktree list | tail -n +2 | cut -d\" \" -f1 | xargs -n1 basename'",
            },
            "worktreeremove": {
                "command": [
                    "!! git worktree remove $1",
                    "shaderrun embers 600ms",
                ],
                "completer": "! $SHELL -c 'git worktree list | tail -n +2 | cut -d\" \" -f1 | xargs -n1 basename'",
            },
            "docs":           "workspaceopen docs:///",
            "help": [
                "workspaceopen docs:///",
                "extensionready rune-agent ? I need help",
            ],
        },
        # Key bindings are owned entirely by the editor preset written to
        # the user config (cmd/rune/preset_<editor>_<os>.yaml). Set a value
        # to "" there to unbind.
        "key_bindings": {},
        # Prompt colors.
        "element_attr":       attr(fg = "default", bg = "default", flags = ["dim"]),
        "manual_attr":        attr(fg = "default", bg = "default"),
        "matched_text_attr":  attr(fg = "blue", bg = "default", flags = ["bold"]),
        "focus_element_attr": attr(fg = "purple", bg = "default"),
        # Glyphs used to stitch the prompt's manual/list separator
        # row into the surrounding window frame. Missing horizontal_left
        # and horizontal_right inherit the effective frame's horizontalbottom:
        # command.frame_charset when set, otherwise the window frame.
        "separator_charset": {
            "left":             "🭼",
            "right":            "🭿",
            # Optional GUI images (file:// or other supported image URIs):
            # "graphics": {
            #     "left":       "file:///separator-left.png",
            #     "horizontal": "file:///separator-tile.png",
            #     "right":      "file:///separator-right.png",
            #     "mode":       "overlay",  # or "replace"
            #     "outset":     {"top": 0, "bottom": 0, "inward": 0},
            # },
        },
        # The prompt frames itself with the window manager's frame_charset
        # and its shader animates focus_frame_charset, along with the
        # separator_charset. A "frame_charset" here, whose missing slots
        # keep the window's, replaces both.
        #
        #     "frame_charset": {
        #         "topleft":          "􀀈",
        #         "topright":         "􀀉",
        #         "bottomleft":       "􀀊",
        #         "bottomright":      "􀀋",
        #         "horizontaltop":    "􀀌",
        #         "horizontalbottom": "􀀍",
        #         "verticalleft":     "􀀎",
        #         "verticalright":    "􀀏",
        #         "graphics":         {"mode": "overlay", ...},
        #     },
    },
    "browser": {
        # What the workspace bar shows: the simplified path ("path"), the
        # workspace number ("number"), or false to disable the bar entirely.
        "workspace_bar": "path",
        "window_manager": {
            # Dim unfocused panes. True/False toggle brightness dimming;
            # "b&w" (or "bw") strips color from unfocused panes instead.
            "dim":                   True,
            "frame":                 True,
            "frame_attr":            attr(fg = "gray", bg = "default"),
            "focus_frame_attr":      attr(fg = "silver", bg = "default"),
            "frame_charset":         GUI_FRAME_CHARSET,
            "focus_frame_charset":   GUI_FRAME_CHARSET,
            # Optional floating-only overrides leave tiled frames untouched.
            # Missing slots inherit frame_charset / focus_frame_charset,
            # respectively; focused floats never inherit the normal override.
            # An empty table keeps the override present with inherited slots.
            # An explicitly empty graphics URI clears that slot.
            # "floating_frame_charset": {"graphics": {
            #     "verticalright": "file:///path/to/float-shadow-right.png",
            # }},
            # "focus_floating_frame_charset": {"graphics": {
            #     "verticalright": "file:///path/to/float-shadow-right.png",
            # }},
            # Fill each window's cells left at the default background, its
            # frame's included while frame_attr and focus_frame_attr keep bg
            # "default": "background_attr" every window's, and
            # "focus_background_attr" the focused window's while more than
            # one is open. With frame charsets of spaces, the frame is
            # padding and the focused background alone marks focus. fg
            # replaces the default foreground, for light backgrounds. What a
            # focus key leaves out inherits the normal key.
            # Without focus_background_attr and focus_background_graphics,
            # the focused window takes the GUI theme's "focus_background"
            # colour, when it has one; {} turns that off.
            # "background_attr":       attr(bg = "default"),
            # "focus_background_attr": attr(bg = "#1b1f2a"),
            # GUI images drawn under each window's text and cell backgrounds:
            # a 9-slice with the frame slot names and "center". Corners take
            # one cell, edges are one cell thick, and "center" covers the
            # interior. "fit" is "fill" (the default) or "tile". Missing focus
            # slots inherit background_graphics, and an empty URI clears one.
            # Where a slice isn't drawn, the background_attr colour shows.
            # "background_graphics": {
            #     "center": "file:///path/to/panel-center.png",
            #     "fit":    "fill",
            # },
            # "focus_background_graphics": {
            #     "topleft":          "file:///path/to/focused-topleft.png",
            #     "topright":         "file:///path/to/focused-topright.png",
            #     "bottomleft":       "file:///path/to/focused-bottomleft.png",
            #     "bottomright":      "file:///path/to/focused-bottomright.png",
            #     "horizontaltop":    "file:///path/to/focused-top.png",
            #     "horizontalbottom": "file:///path/to/focused-bottom.png",
            #     "verticalleft":     "file:///path/to/focused-left.png",
            #     "verticalright":    "file:///path/to/focused-right.png",
            #     "center":           "file:///path/to/focused-center.png",
            # },
            "scroll_bar_attr":       attr(fg = "blue", bg = "default"),
            # The scroll bar's "top_char" draws its first cell and
            # "bottom_char" its last, when it spans two cells or more,
            # and "middle_char" every other cell. The "hover_" keys draw
            # the bar under the pointer. A top or bottom left out is the
            # middle, a middle left out is the frame's right edge, and a
            # hover key left out is the plain one. Older configurations'
            # "scroll_bar_char" and "scroll_bar_hover_char" replace
            # "middle_char" and "hover_middle_char".
            #
            # A "graphics" table names an image for each of the six keys,
            # with the same top, bottom and hover fallbacks:
            #
            #     "graphics": {
            #         "mode":              "replace",
            #         "top_char":          "file:///path/to/top.png",
            #         "middle_char":       "file:///path/to/middle.png",
            #         "bottom_char":       "file:///path/to/bottom.png",
            #         "hover_top_char":    "file:///path/to/hover-top.png",
            #         "hover_middle_char": "file:///path/to/hover-middle.png",
            #         "hover_bottom_char": "file:///path/to/hover-bottom.png",
            #         "outset":            {"left": 0},
            #     },
            #
            # "outset" stretches each image "left" cells to the left, where
            # the pointer grabs the bar too.
            "scroll_bar_charset":    {
                "middle_char":       "▐",
                "hover_middle_char": "█",
            },
            # The focused window's scroll bar while more than one window is
            # open. Keys and graphics slots it leaves out inherit
            # scroll_bar_charset.
            # "focus_scroll_bar_charset": {
            #     "middle_char": "▐",
            #     "graphics":    {"middle_char": "file:///path/to/focused-middle.png"},
            # },
            # Solid bar drawn over floating windows' top frame line.
            # Dragging the bar moves the window, dragging edges resizes
            # it, double-clicking it maximizes the window, and the close
            # icon closes it. The icon and title backgrounds follow the
            # frame foreground.
            #
            # A "graphics" table in window_bar_charset names an image for
            # "left", the bar's first cell, "right", its last, and
            # "horizontal", every cell between. Focused and unfocused
            # windows share them unless focus_window_bar_charset is set:
            #
            #     "graphics": {
            #         "mode":       "replace",
            #         "left":       "file:///path/to/bar-left.png",
            #         "horizontal": "file:///path/to/bar-middle.png",
            #         "right":      "file:///path/to/bar-right.png",
            #         "corner_width": 1,
            #         "outset":     {"top": 0, "bottom": 0, "sides": 0, "inward": 0, "horizontal_top": 0},
            #     },
            #
            # With "mode" "replace", the icon and title sit on the frame's
            # background; with "overlay", on the bar's colors.
            # "corner_width" is how many cells of the bar the left and
            # right images cover, as the window's top corners, in place of
            # the horizontal images. "outset" stretches the left and right
            # images "top" rows up, "bottom" rows down, "sides" cells
            # outward and "inward" cells inward, and the horizontal images
            # "horizontal_top" rows up.
            "window_bar":            True,
            "window_bar_charset":    {
                "left":       "█",
                "horizontal": "█",
                "right":      "█",
            },
            # Optional focused header; missing slots inherit window_bar_charset.
            # "focus_window_bar_charset": {"graphics": {
            #     "left":       "file:///path/to/lavender-left.png",
            #     "horizontal": "file:///path/to/lavender-middle.png",
            #     "right":      "file:///path/to/lavender-right.png",
            # }},
            "close_icon":            "",
            "close_icon_attr":       attr(fg = "red"),
        },
        "union_frames":       False,
        "frameunion_charset": {
            "left":   "🭽",
            "right":  "🭾",
            "top":    "🭿",
            "bottom": "🭼",
        },
        # Separator characters used to space out tab names.
        "focus_tab_attr":          attr(fg = "silver", bg = "default"),
        "dirty_tab_attr":          attr(fg = "red", bg = "default", flags = ["italic"]),
        "non_focus_tab_attr":      attr(fg = "gray", bg = "default"),
        "focus_tab_icon_attr":     attr(fg = "yellow", bg = "default"),
        "non_focus_tab_icon_attr": attr(fg = "silver", bg = "default"),
        "focus_tab_highlight_attr": attr(fg = "red", bg = "default"),
        "focus_tab_highlight_char":  "\U00100006",
        # Layered over the label of a tab not in focus while the pointer is
        # on it, under the colours the tab has of its own.
        "hover_tab_attr":          attr(),
        # A "tab_images" table names images drawn under each tab: "focus"
        # for the tabs shown in a window, falling back to "non_focus" for
        # the others, and "focus_window" for the tab of the window in
        # focus, falling back to "focus". A tab not in focus is drawn over
        # "hover" while the pointer is on it and over "pressed" while a
        # press on it is held, as a tab activates when the button is
        # released over it. "pressed" falls back to "hover" and "hover" to
        # "non_focus". Each names a "left" image for the tab's first cell,
        # a "right" one for its last and a "middle" one for every cell
        # between. "outset" stretches the left and right images "sides"
        # cells outward:
        #
        #     "tab_images": {
        #         "focus":        {
        #             "left":   "file:///path/to/tab-left.png",
        #             "middle": "file:///path/to/tab-middle.png",
        #             "right":  "file:///path/to/tab-right.png",
        #         },
        #         "focus_window": {...},
        #         "non_focus":    {...},
        #         "hover":        {...},
        #         "pressed":      {...},
        #         "outset":       {"sides": 0},
        #     },
        #
        # A "focus_tab_highlight_graphics" table names images for the
        # focus_tab_highlight_char cells of the focused window's tab:
        # "left" for the first cell, "right" for the last and "horizontal"
        # for every cell between, which a left or right left out falls back
        # to. They draw even when focus_tab_highlight_char is "":
        #
        #     "focus_tab_highlight_graphics": {
        #         "mode":       "replace",
        #         "left":       "file:///path/to/highlight-left.png",
        #         "horizontal": "file:///path/to/highlight.png",
        #         "right":      "file:///path/to/highlight-right.png",
        #     },
        # The sounds the tab bar plays: "hover" when the pointer moves onto
        # a tab not in focus and "click" when a tab is clicked. Each is a
        # name from `sounds`, or "" for none.
        "tab_sounds": {
            "hover": "",
            "click": "",
        },
        # Icons for tabs; `terminal` is used for terminal tabs while
        # `default` is the fallback for files.
        "icons": {
            "default":  "",
            "terminal": "",
            "directory": "",
            "open_directory": "",
        },
        # If set, every tab icon rendered by the browser is forced
        # to this single rune, ignoring per-source icons (file
        # glyphs, `browser.icons`, terminal/shell icons, etc.).
        # Empty disables.
        "tab_override_icon": "",
        "tab_name_separator": "   ",
        # Prompt configuration used when Rune asks the user questions.
        #
        # An "images" table names images drawn under the buttons of prompts
        # and of the search box, in place of their background. Each button
        # state names a "left", "middle" and "right" image, as tab_images
        # does:
        #
        #     "images": {
        #         "idle":     {
        #             "left":   "file:///path/to/button-left.png",
        #             "middle": "file:///path/to/button-middle.png",
        #             "right":  "file:///path/to/button-right.png",
        #         },
        #         "selected": {...},
        #         "hover":    {...},
        #         "pressed":  {...},
        #         "outset":   {"top": 1, "bottom": 1, "sides": 1},
        #     },
        #
        # "idle" is required whenever any other state is set. "selected",
        # the button the keyboard is on, and "pressed" fall back to
        # "hover", and "hover" falls back to "idle". "outset" stretches
        # every image "top" rows up and "bottom" rows down, and the left
        # and right images "sides" cells outward.
        #
        # "field_attr" styles where the answers to a prompt's questions
        # are typed, "focus_field_attr" the one the keys go to, and
        # "placeholder_attr" the hint an empty one shows. The fields are
        # framed in the window_manager's "frame_charset" and "frame_attr",
        # the one the keys go to in its "focus_frame_charset" and
        # "focus_frame_attr".
        "prompt": {
            "text_attr":       attr(bg = "gray", flag = "bold"),
            "highlight_attr":  attr(bg = "red", flag = "bold"),
            "background_attr": attr(fg = "default", bg = "default"),
            "field_attr":       attr(fg = "default", bg = "default"),
            "focus_field_attr": attr(fg = "default", bg = "default", flag = "bold"),
            "placeholder_attr": attr(fg = "gray", bg = "default"),
        },
    },
    # Workspace configuration. This configuration is never reloaded.
    "workspace": {
        # Path to the home workspace opened when Rune starts. Defaults to the
        # user's home directory. A leading "~" expands to the user's home
        # directory.
        "home":         "~",
        # Configuration for remote workspaces connected over SSH.
        "ssh":          {
            "timeout":         "5s",
            "skip_preflight":  True,
        },
        # Automatically restore the previous session's files, terminals, and
        # window layout.
        "auto_restore": True,
        # Precedence: wallpaper_shader, then wallpaper_script, then
        # wallpaper_image, then wallpaper_image_ascii, then wallpaper_ascii.
        # The first non-empty one is shown; when all five are "" the built-in
        # Rune logo is.
        # wallpaper_shader is a Kage shader the GUI draws over the whole
        # window: a built-in (gradient, noise, plasma, blaze or inferno) or a
        # .kage file. The terminal UI shows the next wallpaper instead. It
        # animates, looping over duration, when the shader declares Frame or
        # Progress and animate is True.
        # under_frame runs the shader on the frame cells as well.
        # The shader reads the picture of wallpaper_image as imageSrc0, and
        # the PNGs images maps imageSrc0 to imageSrc3 to, each at its own
        # size, to lay out as it chooses.
        "wallpaper_shader": { # this takes a built-in name or .kage file path string, or the following object
            "shader":      "",
            "fps":         30,
            "duration":    "10s",
            "animate":     True,
            "under_frame": True,
            # "seed":   0,  # or "random": sets the Seed uniform
            # "uniforms": {"Tint": "blue"},  # numbers, lists or colours
            # "images": {"imageSrc1": "~/Pictures/paper.png"},
        },
        "wallpaper_image": { # this takes a file path string, or the following object
            "path":   "",
            "width":  "60%", # or number of cells
            "height": "60%", # or number of cells
            "fit":    "contain", # or "cover" or "fill".
        },
        # wallpaper_script is a bash script. Rune runs it on this machine
        # once, and again on workspacereload, and draws what it prints as a
        # terminal would, colors included, trimmed and centered. It may run
        # for 5s and print up to 64 KiB.
        "wallpaper_script":             "",
        "wallpaper_image_ascii":        "",
        "wallpaper_ascii":              "",
        # Characters an image is encoded as ASCII with, from the darkest
        # pixels to the brightest.
        "wallpaper_density_characters": " ▓▓▓▓",
        # wallpaper_attr styles the characters of wallpaper_ascii; image
        # wallpapers take their colors from the image.
        # wallpaper_background_attr fills the window behind any
        # wallpaper, the built-in logo included.
        "wallpaper_attr":               attr(fg = "blue", bg = "default"),
        "wallpaper_background_attr":    attr(bg = "default"),
        # The wallpaper of the focused window while more than one is open,
        # with the same forms and precedence as the keys above. Without a
        # focus_ script, picture, art or text, it shows the script, picture,
        # art or text above; the attributes and density characters left out
        # inherit theirs. With no focus_ key set, it is the wallpaper above.
        # "focus_wallpaper_shader":             "",
        # "focus_wallpaper_script":             "",
        # "focus_wallpaper_image":              "",
        # "focus_wallpaper_image_ascii":        "",
        # "focus_wallpaper_ascii":              "",
        # "focus_wallpaper_density_characters": " ▓▓▓▓",
        # "focus_wallpaper_attr":               attr(fg = "silver", bg = "default"),
        # "focus_wallpaper_background_attr":    attr(bg = "default"),
        # Character drawn on the bottom row of the workspace tab bar to
        # highlight the workspace currently in focus.
        "focus_tab_highlight_char":  "",
        # "tab_images", "focus_tab_highlight_graphics" and "tab_sounds" name
        # images and sounds for the workspace tab bar, as their browser
        # counterparts do; "focus_window", falling back to "focus", is the
        # workspace in focus. The bar takes its colours from
        # browser.*_tab_attr, browser.hover_tab_attr and
        # browser.focus_tab_highlight_attr. Every workspace shares it, so a
        # workspace's own config does not style it.
        "tab_sounds": {
            "hover": "",
            "click": "",
        },
        # Per-workspace notice shown in a floating window when the
        # workspace opens. Either `path` (resolved against the
        # workspace filesystem) or `literal` provides the content;
        # when both are set, `literal` wins. A `.md` path renders as
        # markdown; other paths render as plain text. `show` is
        # "once" (deduplicated by content fingerprint) or "always".
        "notice": {
            "path":    "",
            "literal": "",
            "show":    "once",
        },
    },
    # Private network of your own Rune instances. When joined, this
    # machine serves its workspaces to your other machines, which can
    # then be opened with
    # `workspaceopen rune://<machine>/<path>`. Only machines signed in
    # with your own account are allowed to connect. Manage it with the
    # `network` console command.
    "network": {
        # Whether to join the network on startup. When off, the network
        # stays available through `network up` — no restart needed.
        "auto_join":   True,
        # Name this machine is known by on the network, and the name used
        # in rune:// addresses. Empty uses the machine's hostname.
        "hostname":    "",
        # Port workspaces are served on. Only reachable from the network.
        "port":        7473,
    },
    # Notification pop-up configuration.
    "notifications": {
        "auto_close":   "5s",
        "padding":      1,
        # The progress bar takes the frame's bottom row, so the
        # bottomleft, horizontalbottom and bottomright images of
        # frame_charset are not drawn while it is on.
        "progress_bar": True,
        # A "graphics" table names an image for each of the five keys. The
        # images are not tinted with the notification's level, but in
        # "overlay" mode the clear pixels each one closes in, away from the
        # notification's edge, take the level's color:
        #
        #     "graphics": {
        #         "mode":        "overlay",
        #         "start":       "file:///path/to/start.png",
        #         "current":     "file:///path/to/current.png",
        #         "current_tip": "file:///path/to/tip.png",
        #         "remain":      "file:///path/to/remain.png",
        #         "end":         "file:///path/to/end.png",
        #     },
        "progress_format": {
            "start":       "\U00100000",
            "current":     "\U00100001",
            "current_tip": "\U00100002",
            "remain":      "\U00100003",
            "end":         "\U00100004",
        },
        "attr":            attr(fg = "default", bg = "default"),
        "background_attr": attr(fg = "default", bg = "default"),
        "frame_charset":   GUI_FRAME_CHARSET,
    },
    "terminal": {
        # Whether to respect the title set by the shell.
        "dynamic_tab_name":   True,
        # Maximum emulator lines. Increasing this slows resizing linearly.
        "max_lines":          1000,
        # Number of pre-initialized emulator instances kept in the reservoir.
        # A value of 0 disables the reservoir.
        "initial_reservoir":  1,
        "attr":               attr(fg = "default", bg = "default"),
        "selection_attr":     attr(flags = "reverse"),
        # The sound a program ringing the bell plays: a name from `sounds`,
        # or "" for none. With `rune --tui` any sound rings the host
        # terminal's bell instead.
        "bell":               "warning",
        # Tab attributes used when a bell arrives while the window is unfocused.
        "needs_attention_attr": attr(fg = "red", flags = "blink"),
        # What a program running in the terminal may do with the clipboard
        # through the OSC 52 escape sequence. Reading hands whatever you last
        # copied to any program whose output reaches a terminal, including
        # one on a remote host, so it is off unless you opt in.
        "clipboard": {
            "write": True,
            "read":  False,
        },
        # Program status (OSC 7501), as reported by programs such as
        # `runectl status` or agent harnesses like claude code.
        "status": {
            "enabled":  True,
            # Icons shown for a blocked tab by kind, and for done and error
            # tabs. The defaults are Nerd Font glyphs.
            "icons": {
                "permission": "?",
                "question":   "?",
                "auth":       "@",
                "done":       "",
                "error":      "x",
            },
            "spinner":     "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏",
            "spinner_fps": 10,
            # How content tabs (files, terminals, agent chats) reflect the
            # status their program reported. "progress" splits the label at
            # the reported percentage, painting the completed part with
            # "working_done_attr" and leaving the rest to the
            # animations.active_content_tab effect; False keeps the effect
            # over the full label. The *_attr keys style the tab name in that
            # state and the *_icon_attr keys its icon; "default" colours keep
            # the tab's own.
            "content_tab": {
                "progress":          False,
                "working_done_attr": attr(fg = "default", bg = "default"),
                "blocked_attr":      attr(fg = "default", bg = "default"),
                "done_attr":         attr(fg = "default", bg = "default"),
                "error_attr":        attr(fg = "default", bg = "default"),
                "idle_icon_attr":    attr(fg = "gray"),
                "working_icon_attr": attr(fg = "cyan"),
                "done_icon_attr":    attr(fg = "green"),
                "blocked_icon_attr": attr(fg = "yellow"),
                "error_icon_attr":   attr(fg = "red"),
            },
            # How workspace tabs reflect the most pressing status among the
            # tabs of their workspace. Takes the same keys as content_tab,
            # with the remainder of a working label left to the
            # animations.active_workspace_tab effect.
            "workspace_tab": {
                "progress":          True,
                "working_done_attr": attr(fg = "cyan"),
                "blocked_attr":      attr(fg = "yellow"),
                "done_attr":         attr(fg = "green"),
                "error_attr":        attr(fg = "red"),
                "idle_icon_attr":    attr(fg = "default", bg = "default"),
                "working_icon_attr": attr(fg = "default", bg = "default"),
                "done_icon_attr":    attr(fg = "default", bg = "default"),
                "blocked_icon_attr": attr(fg = "default", bg = "default"),
                "error_icon_attr":   attr(fg = "default", bg = "default"),
            },
            # States a tab entering raises a notification for while it is out
            # of sight, and the minimum time between two such notifications
            # for the same tab. Every new message a program reports is
            # notified on its own, whatever the state and whether or not the
            # tab is in sight.
            "notify":          ["blocked", "error", "done"],
            "notify_interval": "2s",
        },
        # Scrollback search, opened over the terminal itself. Its theme
        # follows editor.standard.search; only the key that opens it can be
        # overridden here.
        "search": {
            "find_key": "<m-f>",
        },
        # Configuration for programs executed via the `!` command.
        "plugin": {
            # Layout of the plugin status bar. Available components include:
            # Command, StatusIcon, ExitStatus, Elapsed, AlignRight, AlignCenter.
            # Pipe operators support bg, fg, bold, italic, underline, reverse,
            # and dim.
            "bar_layout": ' {{ .StatusIcon | bg "gray" | fg "white" }} █▓▒░{{ .AlignCenter}}{{ .Command | fg "white" | bold }}{{ .AlignRight }}  ░▒▓█ {{ .Elapsed | fg "white" | bg "gray" }} ',
            "status_error_icon":   "",
            "status_error_attr":   attr(fg = "red"),
            "status_success_icon": "",
            "status_success_attr": attr(fg = "green"),
            "animation": "⠃⠅⠆⠘⠨⠰⠉⠒⠤⠑⠡⠢⠊⠌⠔⠇⠸⠎⠱⠣⠜⠪⠕⠋⠙⠓⠚⠍⠩⠥⠬⠖⠲⠦⠴⠏⠹⠧⠼⠫⠝⠮⠵⠺⠗⠞⠳⠛⠭⠶⠟⠻⠷⠾⠯⠽⠿",
            "bar_background_attr": attr(bg = "default"),
            # Whether the plugin bar is rendered at the bottom instead of top.
            "bar_align_bottom":    True,
        },
    },
    # Program status (OSC 7501) reported by terminals, agents and console
    # commands, and the :programstatus inbox listing it. Colors left at
    # "default" keep those of what they are drawn over.
    "program_status": {
        # The sound a program entering blocked, error, done or working plays,
        # whether or not its tab is in sight: a name from `sounds`, or "" for
        # none. Turning terminal.status.enabled off turns them off too.
        "sounds": {
            "blocked": "warning",
            "error":   "error",
            "done":    "success",
        },
        # The selected program, and the one under the mouse, all of it: their
        # colors win over those of its text, and the selection's over the
        # hover's.
        "selected_attr": attr(bg = "gray"),
        "hover_attr":    attr(flags = "bold"),
        # Drawn down the left of the selected program. What "marker_attr"
        # leaves at "default" takes the color of browser.focus_tab_highlight_attr
        # and the background of the selection.
        "marker":        "▌",
        "marker_attr":   attr(fg = "default", bg = "default"),
        # The workspace named above each program, and above the program
        # selected or under the mouse, which the gray would blend into the
        # selection. Their colors win over the program's.
        "workspace_attr":           attr(fg = "gray"),
        "workspace_highlight_attr": attr(fg = "silver"),
        # The left end, what is done, what is not, and the right end of the
        # progress bar of a working program, as in "╢░_╟". Ends are colored
        # as what they stand in, so one character all along draws a bar that
        # only its colors split.
        "progress_bar":                     "🬋🬋🬋🬋",
        # Beneath the whole bar, keeping its background over the selection's.
        "progress_attr":                    attr(fg = "default", bg = "default"),
        "progress_done_attr":               attr(fg = "green"),
        "progress_remaining_attr":          attr(fg = "gray"),
        # What is not done of the selected program's bar, which the gray of
        # "progress_remaining_attr" would blend into the selection.
        "progress_remaining_selected_attr": attr(fg = "silver"),
        # The percentage on the bar's right.
        "progress_label_attr":              attr(fg = "default", bg = "default"),
        # Drawn below the programs when there are more out of sight below:
        # nf-fa-arrow_down, as in tutorials.
        "more_below":      "\uf063",
        "more_below_attr": attr(fg = "default", bg = "default"),
        # The text that stands in for the programs and the preview when
        # there is nothing to show.
        "placeholder_attr": attr(fg = "gray"),
        # Fills the program list, which the preview beside it stands apart
        # from by keeping the window's background. Its colors replace the
        # default colors of what is drawn there. Left unset, the background
        # is a shade of the theme's background toward its foreground:
        #
        #     "sidebar_attr": attr(bg = "#262626"),
        #
        # The cells around that fill left in the window's background: "top"
        # under the window bar, "left" and "bottom" inside the frame, and
        # "right" between the program list and the preview. The GUI draws
        # the list half a cell lower, so at 0 the fill stands half a cell
        # below the window bar and half a cell above the frame's bottom
        # line, and the frame's left column is about as wide. A cell is
        # about twice as tall as it is wide, so a column on the right looks
        # as wide again.
        "sidebar_margin": {"top": 0, "left": 0, "bottom": 0, "right": 1},
        # An "images" table names images drawn under each program, in place
        # of the backgrounds of "selected_attr" and "hover_attr", in the
        # shape of browser.prompt.images: "selected" for the selected
        # program, falling back to "hover" for the one under the mouse,
        # falling back to "idle" for the rest. No state is required:
        #
        #     "images": {
        #         "selected": {
        #             "left":   "file:///path/to/entry-left.png",
        #             "middle": "file:///path/to/entry-middle.png",
        #             "right":  "file:///path/to/entry-right.png",
        #         },
        #         "hover":    {...},
        #         "idle":     {...},
        #         "outset":   {"top": 0, "bottom": 0, "sides": 0},
        #     },
        #
        # "marker_graphics" names images for the marker: "top" for the
        # first cell, "bottom" for the last and "vertical" for every cell
        # between, which a top or bottom left out falls back to.
        # "progress_bar_graphics" names images for the progress bar's
        # cells, as "progress_bar" names their characters; an end left out
        # takes the image of the cell it stands in:
        #
        #     "marker_graphics": {
        #         "mode":     "replace",
        #         "top":      "file:///path/to/marker-top.png",
        #         "vertical": "file:///path/to/marker.png",
        #         "bottom":   "file:///path/to/marker-bottom.png",
        #     },
        #     "progress_bar_graphics": {
        #         "mode":   "replace",
        #         "left":   "file:///path/to/progress-left.png",
        #         "filled": "file:///path/to/progress-filled.png",
        #         "empty":  "file:///path/to/progress-empty.png",
        #         "right":  "file:///path/to/progress-right.png",
        #     },
        #
        # "focus" lays any of the style keys above over them while the
        # inbox window is in focus and more than one window is open, to
        # match browser.window_manager's focus_background_attr:
        #
        #     "focus": {
        #         "sidebar_attr": attr(bg = "#2a2a2a"),
        #         "images":       {"selected": {"middle": "file:///path/to/focused-entry.png"}},
        #     },
    },
}


if tui:
    tui_cmd_bindings = {
        "<c-w>":          "tabclose",
        "<c-l>":          "tabnext",
        "<c-h>":          "tabprevious",
        "<c-x><c-v>":     "clipboardpaste",
        "<c-x><c-c>":     "clipboardcopy",
        "<c-x><c-h>":     "windowfocus left",
        "<c-x><c-l>":     "windowfocus right",
        "<c-x><c-j>":     "windowfocus down",
        "<c-x><c-k>":     "windowfocus up",
        "<c-x><c-w>":     "windowclose",
        "<c-x>h":         "windowdefaultsplit h",
        "<c-x>v":         "windowdefaultsplit v",
        "<c-j>":          "lspnextdiagnostic",
        "<c-k>":          "lspprevdiagnostic",
        "<c-x><c-f>":     "windowtogglemaximize",
        "<c-x><c-t>":     "lsp hover",
        "<c-x><c-e>":     "lsp references",
        "<c-x><c-g>":     "lsp definition",
        "<c-x><c-b>":     "lsp format",
        "<c-x><c-p>":     "searchfile",
        "<c-x><c-\\>":    "searchtext",
        "<c-x><enter>":   "terminalneworsplit",
        "<c-x>1":         "workspacefocus 1",
        "<c-x>2":         "workspacefocus 2",
        "<c-x>3":         "workspacefocus 3",
        "<c-x>4":         "workspacefocus 4",
        "<c-x>5":         "workspacefocus 5",
        "<c-x>6":         "workspacefocus 6",
        "<c-x>7":         "workspacefocus 7",
        "<c-x>8":         "workspacefocus 8",
        "<c-x>9":         "workspacefocus 9",
    }

    config = merge(config, {
        "default_attr": attr(fg = "default", bg = "#1e1e1e"),
            "log_path":  "~/.rune/debug.log",
        "log_level": "info",
        "input_mode": ["esc", "mouse"],
        "editor": {
            "vim": {
                "attr":        attr(fg = "default", bg = "#1e1e1e"),
                "message_bar": {"attr": attr(fg = "default", bg = "#1e1e1e")},
                "search_attr": attr(fg = "default", bg = "#1e1e1e", flags = "reverse"),
            },
            "standard": {
                "attr":        attr(fg = "default", bg = "#1e1e1e"),
                "search_attr": attr(fg = "default", bg = "#1e1e1e", flags = "reverse"),
                "search": {
                    "find_key":          "<m-f>",
                    "replace_key":       "<m-r>",
                    "attr":              attr(fg = "default", bg = "#1e1e1e"),
                    "input_attr":        attr(fg = "default", bg = "#1e1e1e"),
                    "placeholder_attr":  attr(fg = "gray", bg = "#1e1e1e"),
                    "frame_attr":        attr(fg = "#3a3a3a", bg = "#1e1e1e"),
                    "focus_frame_attr":  attr(fg = "silver", bg = "#1e1e1e"),
                    "button_attr":       attr(fg = "default", bg = "gray"),
                    "button_hover_attr": attr(fg = "default", bg = "blue"),
                    "match_attr":        attr(fg = "default", bg = "#1e1e1e", flags = "reverse"),
                    "current_match_attr": attr(fg = "default", bg = "#1e1e1e"),
                },
            },
            "aux_bar": {
                "git_del_inline_attr":    attr(fg = "maroon", flags = "bold"),
                "git_add_inline_attr":    attr(fg = "green", flags = "bold"),
                "git_del_locations_attr": attr(bg = "maroon", flags = "dim"),
                "git_add_locations_attr": attr(bg = "green", flags = "dim"),
                "line_number_attr":       attr(fg = "gray", bg = "default"),
                "highlight_cursor_attr":  attr(fg = "white", bg = "gray", flags = "bold"),
            },
            "status_bar": {"background_attr": attr(bg = "gray")},
        },
        "search": {
            "file": {
                "history_key":         "<c-p>",
                "element_attr":        attr(fg = "default", bg = "#1e1e1e"),
                "matched_text_attr":   attr(fg = "#D34728", bg = "#1e1e1e", flags = ["bold"]),
                "count_attr":          attr(fg = "default", bg = "#1e1e1e"),
                "focus_element_attr":  attr(fg = "#c6c6c6", bg = "#1e1e1e", flags = ["bold"]),
            },
            "text": {
                "history_key":         "<c-\\\\>",
                "element_attr":        attr(fg = "default", bg = "#1e1e1e"),
                "matched_text_attr":   attr(fg = "#D34728", bg = "#1e1e1e", flags = ["bold", "italic"]),
                "count_attr":          attr(fg = "default", bg = "#1e1e1e"),
                "focus_element_attr":  attr(fg = "#c6c6c6", bg = "#1e1e1e", flags = ["bold"]),
            },
        },
        "command": {
            "key_bindings": {
                "<c-w>":          "tabclose",
                "<c-l>":          "tabnext",
                "<c-h>":          "tabprevious",
                "<c-x><c-v>":     "clipboardpaste",
                "<c-x><c-c>":     "clipboardcopy",
                "<c-x><c-h>":     "windowfocus left",
                "<c-x><c-l>":     "windowfocus right",
                "<c-x><c-j>":     "windowfocus down",
                "<c-x><c-k>":     "windowfocus up",
                "<c-x><c-w>":     "windowclose",
                "<c-x>h":         "windowdefaultsplit h",
                "<c-x>v":         "windowdefaultsplit v",
                "<c-j>":          "lspnextdiagnostic",
                "<c-k>":          "lspprevdiagnostic",
                "<c-x><c-f>":     "windowtogglemaximize",
                "<c-x><c-t>":     "lsp hover",
                "<c-x><c-e>":     "lsp references",
                "<c-x><c-g>":     "lsp definition",
                "<c-x><c-b>":     "lsp format",
                "<c-x><c-p>":     "searchfile",
                "<c-x><c-\\\\>": "searchtext",
                "<c-x><enter>":   "terminalneworsplit",
                "<c-x>f":         "editfileoncursor",
                "<c-x>1":         "workspacefocus 1",
                "<c-x>2":         "workspacefocus 2",
                "<c-x>3":         "workspacefocus 3",
                "<c-x>4":         "workspacefocus 4",
                "<c-x>5":         "workspacefocus 5",
                "<c-x>6":         "workspacefocus 6",
                "<c-x>7":         "workspacefocus 7",
                "<c-x>8":         "workspacefocus 8",
                "<c-x>9":         "workspacefocus 9",
            },
            "element_attr":      attr(fg = "default", bg = "#1e1e1e"),
            "manual_attr":       attr(fg = "default", bg = "#1e1e1e"),
            "matched_text_attr": attr(fg = "#D34728", bg = "#1e1e1e", flags = ["bold", "italic"]),
            "focus_element_attr":attr(fg = "#c6c6c6", bg = "#1e1e1e", flags = ["bold"]),
            "separator_charset": {
                "left":             "├",
                "right":            "┤",
            },
        },
        "browser": {
            "union_frames": True,
            "window_manager": {
                # Dim unfocused panes. True/False toggle brightness
                # dimming; "b&w" (or "bw") strips color instead.
                "dim":                   True,
                "frame":                 True,
                "frame_attr":            attr(fg = "#3a3a3a", bg = "#1e1e1e"),
                "focus_frame_attr":      attr(fg = "#c6c6c6", bg = "#1e1e1e", flags = "bold"),
                "frame_charset":         TUI_FRAME_CHARSET,
                "focus_frame_charset":   TUI_FRAME_CHARSET,
                "scroll_bar_attr":       attr(fg = "#c6c6c6", bg = "#1e1e1e"),
                "scroll_bar_charset":    {
                    "middle_char":       "┃",
                    "hover_middle_char": "║",
                },
                "window_bar":            False,
            },
            "tab_name_separator":  "  ",
            "frameunion_charset":  {
                "left":   "├",
                "right":  "┤",
                "top":    "┬",
                "bottom": "┴",
            },
            "focus_tab_attr":          attr(fg = "#c6c6c6", bg = "#1e1e1e", flags = ["bold"]),
            "dirty_tab_attr":          attr(fg = "#D34728", bg = "#1e1e1e", flags = ["italic"]),
            "non_focus_tab_attr":      attr(fg = "gray", bg = "#1e1e1e"),
            "focus_tab_icon_attr":     attr(fg = "#c6c6c6", bg = "#1e1e1e", flags = ["bold"]),
            "non_focus_tab_icon_attr": attr(fg = "gray", bg = "#1e1e1e"),
            "focus_tab_highlight_attr": attr(fg = "yellow", bg = "#1e1e1e"),
            "focus_tab_highlight_char": "━",
            "prompt": {
                "text_attr":       attr(fg = "default", bg = "#1e1e1e"),
                "highlight_attr":  attr(fg = "#c6c6c6", bg = "default", flag = "reverse"),
                "background_attr": attr(fg = "default", bg = "#1e1e1e"),
                "field_attr":       attr(fg = "default", bg = "#262626"),
                "focus_field_attr": attr(fg = "#c6c6c6", bg = "#303030"),
            },
        },
        "workspace": {
            "wallpaper_attr":            attr(fg = "#D34728", bg = "#1e1e1e"),
            "wallpaper_background_attr": attr(bg = "#1e1e1e"),
            "focus_tab_highlight_char":  "━",
        },
        "notifications": {
            "attr":            attr(fg = "default", bg = "#1e1e1e"),
            "background_attr": attr(fg = "default", bg = "#1e1e1e"),
            "frame_charset":   TUI_FRAME_CHARSET,
        },
        "program_status": {
            # The theme's colours are not known here: a step up from the
            # #1e1e1e background.
            "sidebar_attr": attr(bg = "#262626"),
        },
        "terminal": {
            "attr":                  attr(fg = "default", bg = "#1e1e1e"),
            "selection_attr":        attr(flags = "reverse"),
            "needs_attention_attr":  attr(fg = "red", flags = "blink"),
            "plugin": {
                "bar_align_bottom":    False,
            },
        },
    })
