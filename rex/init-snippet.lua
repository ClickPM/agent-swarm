-- init-snippet.lua — legacy minimal Rex init.lua snippet for agent-swarm.
-- RECOMMENDED: use the built-in full Rex plugin instead:
--   swarmctl rex install
-- (includes command palette actions, popovers, remote host support, and
-- built-in 0-token watchdog; managed cleanly via `swarmctl rex uninstall`.)
--
-- Manual fallback (load from ~/.config/rex/init.lua, NOT via `rex do`):
--   dofile("/path/to/agent-swarm/rex/init-snippet.lua")
--
-- NOTE on naming: Rex custom action names FORBID dots — `swarm.focus_board`
-- would be rejected. Use underscores: `swarm_focus_board`, `swarm_broadcast`.
-- Actions use the single-table form rex.action{ name = ..., run = fn }.

-- Resolve the swarmctl binary: explicit override, then ~/.local/bin, then PATH.
local function swarmctl_bin()
  local env = os.getenv("SWARMCTL_BIN")
  if env and env ~= "" then return env end
  local home = os.getenv("HOME") or os.getenv("USERPROFILE") or ""
  local candidate = home .. "/.local/bin/swarmctl"
  local f = io.open(candidate, "r")
  if f then
    f:close()
    return candidate
  end
  return "swarmctl"
end

local function swarm_home()
  local h = os.getenv("SWARM_HOME")
  if h and h ~= "" then return h end
  local home = os.getenv("HOME") or os.getenv("USERPROFILE") or ""
  return home .. "/.agent-swarm"
end

-- Discover the active run id: explicit args.run_id wins, otherwise read the
-- <SWARM_HOME>/latest-run pointer file with pure io.open (no Lua sockets).
local function swarm_run_id(args)
  if args and args.run_id and args.run_id ~= "" then return args.run_id end
  local f = io.open(swarm_home() .. "/latest-run", "r")
  if not f then return nil end
  local line = f:read("*l")
  f:close()
  if line then
    line = line:gsub("%s+$", "")
    if line ~= "" then return line end
  end
  return nil
end

-- Action: jump focus to the Swarm Board pane of the active run.
rex.action{
  name = "swarm_focus_board",
  title = "Swarm: Focus Board",
  category = "Swarm",
  args = { run_id = "string?" },
  run = function(ctx, args)
    local run_id = swarm_run_id(args)
    if not run_id then
      rex.log("[swarm] no active run")
      return
    end
    local r, err = rex.exec({ swarmctl_bin(), "plan", "get", "--run", run_id, "--json" })
    if not r or not r.ok then
      rex.log("[swarm] plan get failed: " .. tostring(err or (r and r.stderr)))
      return
    end
    local ok, plan = pcall(rex.json.decode, r.stdout)
    if ok and plan and plan.board_block_id and plan.board_block_id ~= "" then
      rex.session.focus_block{ block_id = plan.board_block_id }
    else
      rex.log("[swarm] no board block yet — run: swarmctl rex-layout --run " .. run_id)
    end
  end,
}

-- Action: prompt for a broadcast and post it to the swarm board.
rex.action{
  name = "swarm_broadcast",
  title = "Swarm: Broadcast…",
  category = "Swarm",
  args = { run_id = "string?", to = "string?", message = "string?" },
  run = function(ctx, args)
    local run_id = swarm_run_id(args)
    if not run_id then
      rex.log("[swarm] no active run")
      return
    end
    local target = (args and args.to and args.to ~= "") and args.to or "all"
    local text = args and args.message
    if not text or text == "" then
      local input, why = rex.ui.input{
        title = "Swarm Broadcast (" .. target .. ")",
        placeholder = "Directive for swarm...",
        confirm = "Broadcast",
      }
      if not input or input == "" then
        rex.log("[swarm] broadcast cancelled" .. (why and (" (" .. tostring(why) .. ")") or ""))
        return
      end
      text = input
    end
    local r, err = rex.exec({ swarmctl_bin(), "broadcast", "--run", run_id,
      "--from", "human", "--to", target, "--json", "--", text })
    if not r or not r.ok then
      rex.log("[swarm] broadcast failed: " .. tostring(err or (r and r.stderr)))
    end
  end,
}

-- Example key bindings (uncomment and adjust to taste):
-- rex.bind("ctrl+shift+b", "swarm_broadcast")
-- rex.bind("ctrl+shift+g", "swarm_focus_board")
