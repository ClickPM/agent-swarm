-- agent-swarm for Rex: orchestrate heterogeneous multi-agent swarms directly
-- from Rex's command palette, keybindings, popovers, and 0-token event hooks.
--
-- Managed by `swarmctl rex install` (loaded from ~/.config/rex/init.lua or
-- %AppData%\rex\init.lua on Windows):
--
--   dofile("/path/to/plugins/agent-swarm/init.lua").setup({
--     bin = { "/path/to/swarmctl" },
--     -- watch = true, -- built-in 0-token OSC 7501 & exit watchdog
--     -- keys = {
--     --   start = "ctrl+shift+s",
--     --   board = "ctrl+shift+g",
--     --   broadcast = "ctrl+shift+b",
--     --   jump = "ctrl+shift+j",
--     -- },
--   })
--
-- Rex runs Lua actions on the client even for remote-host sessions; when
-- `ctx.server ~= nil`, pane commands run on the remote host using that host's
-- `swarmctl` binary. All user inputs passed to remote shells go through POSIX
-- positional arguments ("$1", "$2", ...) and are never interpolated into code.

local M = {}

local SHELL = "com.superlogical.terminal.shell"
local TERMINAL = "com.superlogical.terminal"
local WINDOWS = os.getenv("OS") == "Windows_NT"
local unpack_tbl = table.unpack or unpack

local DEFAULT_PATH = table.concat({
  (os.getenv("HOME") or "") .. "/.local/bin",
  "/opt/homebrew/bin",
  "/usr/local/bin",
  "/usr/bin",
  "/bin",
}, ":")

local HOST_SWARMCTL = [[
swarmctl=${SWARMCTL_BIN:-$(command -v swarmctl 2>/dev/null || true)}
[ -n "$swarmctl" ] || [ ! -x "$HOME/.local/bin/swarmctl" ] || swarmctl="$HOME/.local/bin/swarmctl"
if [ -z "$swarmctl" ] || [ ! -x "$swarmctl" ]; then
  printf 'swarmctl was not found on %s.\n' "$(uname -n)"
  printf 'Install it with: ~/.agents/skills/agent-swarm/scripts/install.sh\n'
  printf 'Press Enter to close.'; read -r _; exit 1
fi
]]

local PRESETS = {
  {
    id = "code-build",
    title = "Code Build (并行开发 + 跨家族验收)",
    subtitle = "explorer + implementers (worktree) + cross-family verifier",
  },
  {
    id = "deep-investigate",
    title = "Deep Investigate (多路并行排查)",
    subtitle = "parallel explorers across hypotheses + synthesis",
  },
  {
    id = "doc-critic",
    title = "Doc / Design Critic (多角色评审)",
    subtitle = "architecture + product + risk reviewers in parallel",
  },
  {
    id = "mass-fix",
    title = "Mass Fix (多模块批量修复)",
    subtitle = "sharded implementers with exclusive file ownership + tester",
  },
  {
    id = "custom",
    title = "Custom Swarm (自定义编排)",
    subtitle = "initialize run & board, then let coordinator plan roles",
  },
}

local ROLE_GROUPS = {
  { id = "implementer", title = "implementer", subtitle = "write code in isolated git worktree" },
  { id = "verifier", title = "verifier", subtitle = "cross-family verification & evidence check" },
  { id = "explorer", title = "explorer", subtitle = "read-only codebase / log investigation" },
  { id = "tester", title = "tester", subtitle = "write & run tests / benchmarks" },
  { id = "designer", title = "designer", subtitle = "UI/UX & visual specification" },
  { id = "doc-writer", title = "doc-writer", subtitle = "documentation & guides" },
}

local FALL_BACK = { unsupported = true, failed = true }

local function trim(s)
  if type(s) ~= "string" then return "" end
  return (s:gsub("^%s+", ""):gsub("%s+$", ""))
end

local function log_msg(level, msg)
  if type(rex.log) ~= "function" then return end
  local ok = pcall(rex.log, level, "[agent-swarm] " .. tostring(msg))
  if not ok then pcall(rex.log, "[agent-swarm] " .. tostring(msg)) end
end

local function file_path_from_uri(url)
  if type(url) ~= "string" then return nil end
  local path = url:match("^file://[^/]*(/.*)$")
  if path == nil then return nil end
  path = path:gsub("%%(%x%x)", function(hex)
    return string.char(tonumber(hex, 16))
  end)
  return path:match("^/(%a:/.*)$") or path
end

local function cwd_of(ctx)
  if ctx == nil or ctx.block_id == nil then return nil end
  local ok_proc, info = pcall(rex.block.call, TERMINAL, "process", { block_id = ctx.block_id })
  if ok_proc and type(info) == "table" and type(info.foreground) == "table"
    and type(info.foreground.cwd) == "string" and info.foreground.cwd ~= "" then
    return info.foreground.cwd
  end
  local ok_pwd, pwd = pcall(rex.block.call, TERMINAL, "pwd", { block_id = ctx.block_id })
  if not ok_pwd or type(pwd) ~= "table" then return nil end
  return file_path_from_uri(pwd.pwd)
end

local function can_ask()
  return type(rex.ui) == "table" and type(rex.ui.pick) == "function"
end

local function ask_pick(spec)
  if type(rex.ui) ~= "table" or type(rex.ui.pick) ~= "function" then
    return nil, "fallback"
  end
  local answer, reason, detail = rex.ui.pick(spec)
  if answer ~= nil then return answer, nil end
  if FALL_BACK[reason] then
    if detail ~= nil then log_msg("warn", "palette pick failed: " .. tostring(detail)) end
    return nil, "fallback"
  end
  if reason == "busy" then
    error("agent-swarm: Rex is already asking another prompt. Finish or cancel it first.", 0)
  end
  return nil, reason
end

local function ask_input(spec)
  if type(rex.ui) ~= "table" or type(rex.ui.input) ~= "function" then
    return nil, "fallback"
  end
  local answer, reason, detail = rex.ui.input(spec)
  if answer ~= nil then return answer, nil end
  if FALL_BACK[reason] then
    if detail ~= nil then log_msg("warn", "palette input failed: " .. tostring(detail)) end
    return nil, "fallback"
  end
  if reason == "busy" then
    error("agent-swarm: Rex is already asking another prompt. Finish or cancel it first.", 0)
  end
  return nil, reason
end

local function status_badge(status)
  if status == "working" then return "● working"
  elseif status == "done" then return "✓ done"
  elseif status == "blocked" then return "▲ blocked"
  elseif status == "error" then return "✗ error"
  elseif status == "active" then return "● active"
  elseif status == "completed" then return "✓ completed"
  else return tostring(status or "unknown")
  end
end

function M.setup(opts)
  opts = opts or {}
  local bin = opts.bin or { "swarmctl" }
  if type(bin) == "string" then bin = { bin } end

  local env = {}
  if opts.path ~= nil or not WINDOWS then
    env.PATH = opts.path or DEFAULT_PATH
  end

  local function argv(...)
    local out = {}
    for _, part in ipairs(bin) do out[#out + 1] = part end
    for _, part in ipairs({ ... }) do out[#out + 1] = part end
    return out
  end

  local function run_local(...)
    local res, err = rex.exec(argv(...), { env = env, timeout = 15 })
    if res == nil then
      return nil, "swarmctl failed to start: " .. tostring(err)
    end
    if not res.ok then
      local why = trim(res.stderr or res.stdout or "")
      return nil, (why ~= "" and why or "swarmctl exited with an error")
    end
    return res.stdout or "", nil
  end

  local function run_json(...)
    local stdout, err = run_local(...)
    if stdout == nil then return nil, err end
    local ok, value = pcall(rex.json.decode, stdout)
    if not ok then
      return nil, "invalid JSON from swarmctl: " .. tostring(value)
    end
    return value, nil
  end

  -- Wraps a command so errors stay visible until Enter is pressed.
  local function hold_cmd(script_body, ...)
    local out = { "sh", "-c", HOST_SWARMCTL .. script_body .. "\nstatus=$?\nif [ \"$status\" -ne 0 ]; then\n  printf '\\nPress Enter to close.'\n  read -r _\nfi\nexit \"$status\"\n", "swarmctl-rex" }
    for _, part in ipairs({ ... }) do out[#out + 1] = part end
    return out
  end

  local function hold_always_cmd(script_body, ...)
    local out = { "sh", "-c", HOST_SWARMCTL .. script_body .. "\nprintf '\\nPress Enter to close.'\nread -r _\n", "swarmctl-rex" }
    for _, part in ipairs({ ... }) do out[#out + 1] = part end
    return out
  end

  local function remote_cmd(...)
    local out = { "sh", "-c", HOST_SWARMCTL .. 'exec "$swarmctl" "$@"', "swarmctl-rex" }
    for _, part in ipairs({ ... }) do out[#out + 1] = part end
    return out
  end

  local function pane_cmd(ctx, ...)
    if ctx ~= nil and ctx.server ~= nil then
      return remote_cmd(...)
    end
    return argv(...)
  end

  local function open_split(ctx, label, command, dir, focus)
    local options = { command = command }
    if dir ~= nil and dir ~= "" then options.cwd = dir end
    local layout = { block = { flavor = SHELL, label = label, options = options } }
    if ctx == nil or ctx.block_id == nil then
      local res, err = rex.session.new_window{ label = label, layout = layout, focus = focus ~= false }
      if err ~= nil then error("agent-swarm: couldn't open tab: " .. tostring(err), 0) end
      return res
    end
    local res, err = rex.session.new_split{
      anchor_id = ctx.block_id,
      direction = "horizontal",
      side = "after",
      focus = focus ~= false,
      layout = layout,
    }
    if err ~= nil then error("agent-swarm: couldn't open pane: " .. tostring(err), 0) end
    return res
  end

  local function open_popover(ctx, label, command, dir, bounds)
    local options = { command = command }
    if dir ~= nil and dir ~= "" then options.cwd = dir end
    local _, err = rex.session.new_layer{
      bounds = bounds or { 0.08, 0.08, 0.84, 0.84 },
      focus = true,
      layout = { block = { flavor = SHELL, label = label, options = options } },
    }
    if err ~= nil then error("agent-swarm: couldn't open popover: " .. tostring(err), 0) end
  end

  local function block_exists_in_session(ctx, block_id)
    if block_id == nil or block_id == "" or ctx == nil or ctx.session_id == nil then
      return false
    end
    local ok, listed = pcall(rex.session.list_blocks, { session_id = ctx.session_id })
    if not ok or type(listed) ~= "table" or type(listed.blocks) ~= "table" then
      return false
    end
    for _, b in ipairs(listed.blocks) do
      if b.block_id == block_id or b.id == block_id then
        return true
      end
    end
    return false
  end

  -- Picks a run locally via `swarmctl runs --json`.
  -- If `prefer_active` is true and only 1 active run exists (and `force_pick` is false),
  -- returns it directly without prompting.
  local function pick_run_local(status_filter, title, prefer_single, force_pick)
    local runs, err = run_json("runs", "--status", status_filter or "all", "--limit", "25", "--json")
    if runs == nil then
      error("agent-swarm: couldn't list runs: " .. tostring(err), 0)
    end
    if #runs == 0 then
      return nil, "empty"
    end
    if prefer_single and not force_pick then
      if #runs == 1 then return runs[1], nil end
      for _, r in ipairs(runs) do
        if r.latest and r.status == "active" then
          return r, nil
        end
      end
    end
    if not can_ask() then
      return runs[1], nil
    end
    local items = {}
    for _, r in ipairs(runs) do
      local tag = status_badge(r.status)
      local latest_mark = r.latest and " ★" or ""
      local stats = string.format("%s · %d members (%d working, %d done)",
        tag, r.member_count or 0, r.working_count or 0, r.done_count or 0)
      items[#items + 1] = {
        id = r.run_id,
        title = (r.title ~= "" and r.title or r.run_id) .. latest_mark,
        subtitle = string.format("[%s] %s · %s", r.project_slug or "", r.run_id, stats),
      }
    end
    local picked, reason = ask_pick{
      title = title or "Select Swarm Run",
      placeholder = "Search runs by title, project, or run ID",
      items = items,
    }
    if picked == nil then return nil, reason end
    for _, r in ipairs(runs) do
      if r.run_id == picked then return r, nil end
    end
    return nil, "cancelled"
  end

  local function resolve_run_local(args, status_filter, title, prefer_single, force_pick)
    if args and type(args.run_id) == "string" and args.run_id ~= "" then
      local plan, err = run_json("plan", "get", "--run", args.run_id, "--json")
      if plan == nil then
        error("agent-swarm: run not found (" .. tostring(err) .. ")", 0)
      end
      return {
        run_id = plan.run_id,
        project_slug = plan.project_slug,
        project_dir = plan.project_dir,
        title = plan.goal and plan.goal.title or plan.run_id,
        status = plan.status,
        board_block_id = plan.board_block_id,
        coord_block_id = plan.coord_block_id,
      }, nil
    end
    return pick_run_local(status_filter, title, prefer_single, force_pick)
  end

  local function write_to_block(block_id, text)
    if block_id == nil or block_id == "" then return false end
    local clean = text:gsub("[\r\n]+", " ")
    local ok, _, err = pcall(rex.block.call, TERMINAL, "write", {
      block_id = block_id,
      data = clean .. "\r",
    })
    if not ok or err ~= nil then
      log_msg("warn", "couldn't write to coordinator block: " .. tostring(err))
      return false
    end
    return true
  end

  local function register(spec)
    rex.action(spec)
    local short = spec.name:match("^swarm_(.+)$")
    local key = opts.keys and short and opts.keys[short]
    if key then
      rex.bind(key, spec.name)
    end
  end

  -- 1. Swarm: Start New Run… ------------------------------------------------
  register({
    name = "swarm_start",
    title = "Swarm: Start New Run…",
    description = "Initialize a new Agent Swarm run in the current directory, open the right-pane TUI board, and brief the current agent pane.",
    category = "Agent Swarm",
    keywords = "swarm agent multi-agent start init launch board coordinator",
    args = { title = "string?", preset = "string?" },
    run = function(ctx, args)
      local preset = args and args.preset or ""
      if preset == "" and can_ask() then
        local chosen, reason = ask_pick{
          title = "Start Agent Swarm — Choose Preset",
          placeholder = "Pick a swarm orchestration preset",
          items = PRESETS,
        }
        if chosen == nil then return end
        preset = chosen
      end
      if preset == "" then preset = "code-build" end

      local title = args and args.title or ""
      if trim(title) == "" then
        local entered, reason = ask_input{
          title = "Swarm Goal / Title (" .. preset .. ")",
          placeholder = "Describe the goal to split across parallel agents...",
          confirm = "Start Swarm",
        }
        if entered == nil or trim(entered) == "" then return end
        title = trim(entered)
      end

      local dir = cwd_of(ctx) or os.getenv("HOME") or os.getenv("USERPROFILE") or "."
      if ctx ~= nil and ctx.server ~= nil then
        -- Remote host: run init + rex-layout directly on the remote host.
        local script = [=[
title="$1"
preset="$2"
coord="$3"
dir="$4"
[ -n "$dir" ] && cd "$dir" 2>/dev/null || true
run_id=$("$swarmctl" init --project "$PWD" --title "$title" --line "preset=$preset" --runtime rex --coord-block "$coord" --json | sed -n 's/.*"run_id":[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)
if [ -z "$run_id" ]; then
  echo "Failed to initialize swarm run."
  exit 1
fi
exec "$swarmctl" tui --run "$run_id"
]=]
        open_split(ctx, "Swarm Board", hold_cmd(script, title, preset, ctx.block_id or "", dir), dir, false)
        return
      end

      local init_args = {
        "init",
        "--project", dir,
        "--title", title,
        "--line", "preset=" .. preset,
        "--runtime", "rex",
        "--json",
      }
      if ctx ~= nil and ctx.block_id ~= nil and ctx.block_id ~= "" then
        init_args[#init_args + 1] = "--coord-block"
        init_args[#init_args + 1] = ctx.block_id
      end
      local res, err = run_json(unpack_tbl(init_args))
      if res == nil or type(res.run_id) ~= "string" then
        error("agent-swarm: init failed: " .. tostring(err), 0)
      end
      local run_id = res.run_id

      -- Open right-pane TUI board (45% split, keep focus on Coordinator).
      local layout_ok = false
      if ctx ~= nil and ctx.block_id ~= nil and ctx.block_id ~= "" then
        local lres = run_json("rex-layout", "--run", run_id, "--coord-block", ctx.block_id, "--ratio", "45", "--json")
        if lres ~= nil then layout_ok = true end
      end
      if not layout_ok then
        open_split(ctx, "Swarm Board", argv("tui", "--run", run_id), dir, false)
      end

      -- If invoked from an interactive pane, hand off context to the coordinator.
      if ctx ~= nil and ctx.block_id ~= nil and opts.auto_brief ~= false then
        local prompt = string.format(
          "/agent-swarm 使用已初始化的 Run %s (preset=%s, project=%s) 编排任务：%s",
          run_id, preset, dir, title
        )
        write_to_block(ctx.block_id, prompt)
      end
    end,
  })

  -- 2. Swarm: Open / Focus Board --------------------------------------------
  local function run_board(ctx, args)
    local dir = cwd_of(ctx)
    if ctx ~= nil and ctx.server ~= nil then
      local run_id = args and args.run_id or ""
      if run_id ~= "" then
        open_split(ctx, "Swarm Board", remote_cmd("tui", "--run", run_id), dir, true)
      else
        open_split(ctx, "Swarm Board", remote_cmd("tui"), dir, true)
      end
      return
    end

    local force_pick = args and (args.pick == true or args.pick == "true")
    local run, reason = resolve_run_local(args, "all", "Open Swarm Board", not force_pick, force_pick)
    if run == nil then
      if reason == "empty" then
        error("agent-swarm: no swarm runs found. Start one with Swarm: Start New Run…", 0)
      end
      return
    end

    if run.board_block_id and run.board_block_id ~= "" and block_exists_in_session(ctx, run.board_block_id) then
      rex.session.focus_block{ block_id = run.board_block_id }
      return
    end

    if ctx ~= nil and ctx.block_id ~= nil and ctx.block_id ~= "" then
      local lres = run_json("rex-layout", "--run", run.run_id, "--coord-block", ctx.block_id, "--ratio", "45", "--json")
      if lres ~= nil and type(lres.board_block_id) == "string" and lres.board_block_id ~= "" then
        rex.session.focus_block{ block_id = lres.board_block_id }
        return
      end
    end
    open_split(ctx, "Swarm Board", argv("tui", "--run", run.run_id), run.project_dir or dir, true)
  end

  register({
    name = "swarm_board",
    title = "Swarm: Open / Focus Board",
    description = "Focus the active Swarm TUI board pane, or open one beside the current pane.",
    category = "Agent Swarm",
    keywords = "swarm board tui focus dashboard status runs",
    args = { run_id = "string?", pick = "boolean?" },
    run = run_board,
  })

  -- Backwards-compatible alias for earlier init-snippet.lua bindings.
  rex.action{
    name = "swarm_focus_board",
    title = "Swarm: Focus Board (Pick Run…)",
    description = "Pick any active or historical Swarm run and open or focus its TUI board.",
    category = "Agent Swarm",
    keywords = "swarm board pick history switch run",
    args = { run_id = "string?" },
    run = function(ctx, args)
      local merged = { run_id = args and args.run_id or nil, pick = true }
      run_board(ctx, merged)
    end,
  }

  -- 3. Swarm: Board Popover -------------------------------------------------
  register({
    name = "swarm_board_popup",
    title = "Swarm: Board Popover",
    description = "Open the Swarm TUI board in a floating popover layer over the current window (press q to dismiss).",
    category = "Agent Swarm",
    keywords = "swarm board popover float overlay modal tui",
    args = { run_id = "string?" },
    run = function(ctx, args)
      local dir = cwd_of(ctx)
      if ctx ~= nil and ctx.server ~= nil then
        local run_id = args and args.run_id or ""
        if run_id ~= "" then
          open_popover(ctx, "Swarm Board", remote_cmd("tui", "--run", run_id), dir)
        else
          open_popover(ctx, "Swarm Board", remote_cmd("tui"), dir)
        end
        return
      end
      local run, reason = resolve_run_local(args, "all", "Swarm Board Popover", true, false)
      if run == nil then
        if reason == "empty" then
          error("agent-swarm: no swarm runs found.", 0)
        end
        return
      end
      open_popover(ctx, "Swarm Board · " .. (run.title or run.run_id),
        argv("tui", "--run", run.run_id), run.project_dir or dir)
    end,
  })

  -- 4. Swarm: Jump to Member… -----------------------------------------------
  register({
    name = "swarm_jump",
    title = "Swarm: Jump to Member…",
    description = "Pick a member from the active Swarm roster and focus its Rex tab/pane.",
    category = "Agent Swarm",
    keywords = "swarm member worker tab pane jump focus roster",
    args = { run_id = "string?", member = "string?" },
    run = function(ctx, args)
      if ctx ~= nil and ctx.server ~= nil then
        error("agent-swarm: Jump to Member… in a remote session is best done from Swarm: Board Popover (press 'o' on any member).", 0)
      end
      local run, reason = resolve_run_local(args, "active", "Jump to Member — Select Run", true, false)
      if run == nil and reason == "empty" then
        run, reason = resolve_run_local(args, "all", "Jump to Member — Select Run", true, false)
      end
      if run == nil then
        if reason == "empty" then error("agent-swarm: no swarm runs found.", 0) end
        return
      end
      local roster, err = run_json("roster", "list", "--run", run.run_id, "--json")
      if roster == nil or type(roster.members) ~= "table" then
        error("agent-swarm: couldn't load roster: " .. tostring(err), 0)
      end

      local target_id = args and args.member or ""
      local members = roster.members
      if target_id == "" then
        local items = {}
        for _, m in ipairs(members) do
          local has_pane = type(m.rex_block_id) == "string" and m.rex_block_id ~= ""
          local agent_info = (m.agent or "") .. ((m.model and m.model ~= "") and ("/" .. m.model) or "")
          local sub = string.format("%s · %s · %s%s",
            status_badge(m.status),
            m.role_group or "worker",
            agent_info ~= "" and agent_info or "cli",
            has_pane and "" or " (no Rex pane)")
          if type(m.note) == "string" and m.note ~= "" then
            sub = sub .. " — " .. m.note
          end
          items[#items + 1] = {
            id = m.id,
            title = "@" .. m.id,
            subtitle = sub,
          }
        end
        if #items == 0 then
          error("agent-swarm: roster is empty for run " .. run.run_id, 0)
        end
        local picked = ask_pick{
          title = "Jump to Swarm Member (" .. (run.title or run.run_id) .. ")",
          placeholder = "Filter members by @id, role, or status",
          items = items,
        }
        if picked == nil then return end
        target_id = picked
      end

      for _, m in ipairs(members) do
        if m.id == target_id then
          if type(m.rex_block_id) == "string" and m.rex_block_id ~= "" then
            rex.session.focus_block{ block_id = m.rex_block_id }
            return
          end
          error("agent-swarm: @" .. target_id .. " has no Rex pane recorded.", 0)
        end
      end
      error("agent-swarm: member @" .. target_id .. " not found in roster.", 0)
    end,
  })

  -- 5. Swarm: Broadcast… ----------------------------------------------------
  register({
    name = "swarm_broadcast",
    title = "Swarm: Broadcast…",
    description = "Send a sticky human broadcast directive to all swarm members, the coordinator, a role group, or a specific member.",
    category = "Agent Swarm",
    keywords = "swarm broadcast steer directive message alert human",
    args = { run_id = "string?", to = "string?", message = "string?" },
    run = function(ctx, args)
      local target = args and args.to or ""
      local text = args and args.message or ""

      if ctx ~= nil and ctx.server ~= nil then
        if target == "" then target = "all" end
        if trim(text) == "" then
          local entered = ask_input{
            title = "Swarm Broadcast (" .. target .. ", remote)",
            placeholder = "Directive for remote swarm...",
            confirm = "Broadcast",
          }
          if entered == nil or trim(entered) == "" then return end
          text = trim(entered)
        end
        local run_id = args and args.run_id or ""
        local script
        if run_id ~= "" then
          script = '"$swarmctl" broadcast --run "$1" --from human --to "$2" --json -- "$3"'
          open_popover(ctx, "Swarm Broadcast", hold_cmd(script, run_id, target, text), cwd_of(ctx), { 0.25, 0.3, 0.5, 0.25 })
        else
          script = '"$swarmctl" broadcast --from human --to "$1" --json -- "$2"'
          open_popover(ctx, "Swarm Broadcast", hold_cmd(script, target, text), cwd_of(ctx), { 0.25, 0.3, 0.5, 0.25 })
        end
        return
      end

      local run, reason = resolve_run_local(args, "active", "Broadcast — Select Run", true, false)
      if run == nil and reason == "empty" then
        run, reason = resolve_run_local(args, "all", "Broadcast — Select Run", true, false)
      end
      if run == nil then
        if reason == "empty" then error("agent-swarm: no swarm runs found.", 0) end
        return
      end

      if target == "" and can_ask() then
        local items = {
          { id = "all", title = "@all", subtitle = "Broadcast to coordinator + all workers" },
          { id = "coordinator", title = "@coordinator", subtitle = "Wake coordinator only" },
        }
        local roster = run_json("roster", "list", "--run", run.run_id, "--json")
        local seen_roles = { coordinator = true }
        if type(roster) == "table" and type(roster.members) == "table" then
          for _, m in ipairs(roster.members) do
            if m.role_group and m.role_group ~= "" and not seen_roles[m.role_group] then
              seen_roles[m.role_group] = true
              items[#items + 1] = {
                id = m.role_group,
                title = "@" .. m.role_group .. " (role)",
                subtitle = "All members in role group " .. m.role_group,
              }
            end
          end
          for _, m in ipairs(roster.members) do
            if m.id ~= "coordinator" then
              items[#items + 1] = {
                id = m.id,
                title = "@" .. m.id,
                subtitle = status_badge(m.status) .. " · " .. (m.role_group or "worker"),
              }
            end
          end
        end
        local chosen = ask_pick{
          title = "Swarm Broadcast Target (" .. (run.title or run.run_id) .. ")",
          placeholder = "Choose who receives this directive",
          items = items,
        }
        if chosen == nil then return end
        target = chosen
      end
      if target == "" then target = "all" end

      if trim(text) == "" then
        local entered = ask_input{
          title = "Swarm Broadcast → @" .. target,
          placeholder = "Type sticky directive (wakes target pane automatically)...",
          confirm = "Broadcast",
        }
        if entered == nil or trim(entered) == "" then return end
        text = trim(entered)
      end

      local _, err = run_local("broadcast", "--run", run.run_id, "--from", "human", "--to", target, "--json", "--", text)
      if err ~= nil then
        error("agent-swarm: broadcast failed: " .. tostring(err), 0)
      end
    end,
  })

  -- 6. Swarm: Spawn Worker… -------------------------------------------------
  register({
    name = "swarm_spawn",
    title = "Swarm: Spawn Worker…",
    description = "Spawn a new worker in a role-grouped Rex tab with optional isolated git worktree.",
    category = "Agent Swarm",
    keywords = "swarm spawn worker agent role tab worktree claude codex pi grok",
    args = { run_id = "string?", role_group = "string?", id = "string?", agent = "string?", isolation = "string?" },
    run = function(ctx, args)
      if ctx ~= nil and ctx.server ~= nil then
        error("agent-swarm: Spawn Worker… requires local CLI discovery; run `swarmctl rex-spawn` in a remote pane.", 0)
      end
      local run, reason = resolve_run_local(args, "active", "Spawn Worker — Select Active Run", true, false)
      if run == nil then
        if reason == "empty" then error("agent-swarm: no active swarm run found.", 0) end
        return
      end

      local role = args and args.role_group or ""
      if role == "" then
        local chosen = ask_pick{
          title = "Spawn Worker — Role Group",
          placeholder = "Choose role tab group (role:<group>)",
          items = ROLE_GROUPS,
        }
        if chosen == nil then return end
        role = chosen
      end

      local member_id = args and args.id or ""
      if trim(member_id) == "" then
        local entered = ask_input{
          title = "Worker Member ID (role: " .. role .. ")",
          placeholder = "e.g. impl-1, verifier-1, explorer-2",
          confirm = "Next",
        }
        if entered == nil or trim(entered) == "" then return end
        member_id = trim(entered):gsub("^@", "")
      end

      local agent = args and args.agent or ""
      if agent == "" then
        local env_info = run_json("env", "--json")
        local cli_items = {}
        if type(env_info) == "table" and type(env_info.available_clis) == "table" then
          for _, cli in ipairs(env_info.available_clis) do
            cli_items[#cli_items + 1] = { id = cli, title = cli, subtitle = "detected on this machine" }
          end
        end
        if #cli_items == 0 then
          cli_items = {
            { id = "claude", title = "claude", subtitle = "Claude Code CLI" },
            { id = "codex", title = "codex", subtitle = "Codex CLI" },
            { id = "pi", title = "pi", subtitle = "Pi Coding Agent" },
            { id = "grok", title = "grok", subtitle = "Grok CLI" },
          }
        end
        local chosen = ask_pick{
          title = "Spawn @" .. member_id .. " — Choose Agent CLI",
          placeholder = "Select installed coding agent CLI",
          items = cli_items,
        }
        if chosen == nil then return end
        agent = chosen
      end

      local isolation = args and args.isolation or ""
      if isolation == "" then
        local default_iso = (role == "implementer" or role == "tester") and "worktree" or "shared"
        local iso_items = {
          {
            id = "worktree",
            title = "Isolated Git Worktree" .. (default_iso == "worktree" and " (Recommended)" or ""),
            subtitle = "Create ~/.agent-swarm/worktrees/... branch for safe parallel edits",
          },
          {
            id = "shared",
            title = "Shared Project Directory" .. (default_iso == "shared" and " (Recommended)" or ""),
            subtitle = "Read-only / shared workspace (" .. (run.project_dir or ".") .. ")",
          },
        }
        local chosen = ask_pick{
          title = "Workspace Isolation for @" .. member_id,
          placeholder = "Choose shared or git worktree isolation",
          items = iso_items,
        }
        if chosen == nil then return end
        isolation = chosen
      end

      local worker_cwd = run.project_dir or cwd_of(ctx) or "."
      if isolation == "worktree" then
        local wt, wt_err = run_json("worktree", "create", "--run", run.run_id, "--member", member_id, "--json")
        if wt == nil or type(wt.worktree_path) ~= "string" then
          error("agent-swarm: worktree create failed: " .. tostring(wt_err), 0)
        end
        worker_cwd = wt.worktree_path
      end

      local _, r_err = run_local(
        "roster", "add",
        "--run", run.run_id,
        "--id", member_id,
        "--role-group", role,
        "--agent", agent,
        "--isolation", isolation,
        "--json"
      )
      if r_err ~= nil then
        log_msg("warn", "roster add notice: " .. tostring(r_err))
      end

      local spawned, s_err = run_json(
        "rex-spawn",
        "--run", run.run_id,
        "--id", member_id,
        "--role-group", role,
        "--agent", agent,
        "--cwd", worker_cwd,
        "--json"
      )
      if spawned == nil then
        error("agent-swarm: rex-spawn failed: " .. tostring(s_err), 0)
      end
    end,
  })

  -- 7. Swarm: Landing Check -------------------------------------------------
  register({
    name = "swarm_landing_check",
    title = "Swarm: Landing Check",
    description = "Audit all isolated git worktrees and member statuses before merging or stopping a run.",
    category = "Agent Swarm",
    keywords = "swarm landing check worktree git dirty clean audit merge",
    args = { run_id = "string?" },
    run = function(ctx, args)
      local dir = cwd_of(ctx)
      if ctx ~= nil and ctx.server ~= nil then
        local run_id = args and args.run_id or ""
        local script = run_id ~= ""
          and 'printf "=== Roster ===\\n"; "$swarmctl" roster list --run "$1"; printf "\\n=== Worktree Landing Check ===\\n"; "$swarmctl" worktree landing-check --run "$1"'
          or 'printf "=== Roster ===\\n"; "$swarmctl" roster list; printf "\\n=== Worktree Landing Check ===\\n"; "$swarmctl" worktree landing-check'
        open_popover(ctx, "Swarm Landing Check",
          run_id ~= "" and hold_always_cmd(script, run_id) or hold_always_cmd(script), dir)
        return
      end

      local run, reason = resolve_run_local(args, "active", "Landing Check — Select Run", true, false)
      if run == nil and reason == "empty" then
        run, reason = resolve_run_local(args, "all", "Landing Check — Select Run", true, false)
      end
      if run == nil then
        if reason == "empty" then error("agent-swarm: no swarm runs found.", 0) end
        return
      end

      local cmd
      if WINDOWS then
        local exe = bin[1]
        local ps = string.format(
          "& '%s' roster list --run '%s'; Write-Host ''; Write-Host '=== Worktree Landing Check ==='; & '%s' worktree landing-check --run '%s'; Write-Host ''; Read-Host 'Press Enter to close'",
          exe:gsub("'", "''"), run.run_id:gsub("'", "''"),
          exe:gsub("'", "''"), run.run_id:gsub("'", "''")
        )
        cmd = { "pwsh.exe", "-NoProfile", "-Command", ps }
      else
        local script = 'printf "=== Roster ===\\n"; "$swarmctl" roster list --run "$1"; printf "\\n=== Worktree Landing Check ===\\n"; "$swarmctl" worktree landing-check --run "$1"'
        cmd = hold_always_cmd(script, run.run_id)
      end
      open_popover(ctx, "Landing Check · " .. (run.title or run.run_id), cmd, run.project_dir or dir)
    end,
  })

  -- 8. Swarm: Stop Run… -----------------------------------------------------
  register({
    name = "swarm_stop",
    title = "Swarm: Stop Run…",
    description = "Gracefully stop the Swarm daemon, mark the run completed, and optionally close all Swarm Rex panes.",
    category = "Agent Swarm",
    keywords = "swarm stop finish close cleanup shutdown panes",
    args = { run_id = "string?", close_panes = "boolean?" },
    run = function(ctx, args)
      local close_panes = args and (args.close_panes == true or args.close_panes == "true")
      local mode_chosen = args and args.close_panes ~= nil

      if not mode_chosen and can_ask() then
        local choice = ask_pick{
          title = "Stop Swarm Run — Pane Handling",
          placeholder = "Keep panes for review or close them cleanly?",
          items = {
            { id = "keep", title = "Stop Run (Keep Panes)", subtitle = "Stop daemon & mark completed; keep board/worker terminals open" },
            { id = "close", title = "Stop Run & Close Rex Panes", subtitle = "Stop daemon, mark completed, and close board + worker panes" },
          },
        }
        if choice == nil then return end
        close_panes = (choice == "close")
      end

      if ctx ~= nil and ctx.server ~= nil then
        local run_id = args and args.run_id or ""
        local flag = close_panes and "--close-rex-panes" or ""
        local script
        if run_id ~= "" then
          script = flag ~= ""
            and '"$swarmctl" stop --run "$1" --close-rex-panes --json'
            or '"$swarmctl" stop --run "$1" --json'
          open_popover(ctx, "Swarm Stop", hold_cmd(script, run_id), cwd_of(ctx), { 0.25, 0.3, 0.5, 0.25 })
        else
          script = flag ~= ""
            and '"$swarmctl" stop --close-rex-panes --json'
            or '"$swarmctl" stop --json'
          open_popover(ctx, "Swarm Stop", hold_cmd(script), cwd_of(ctx), { 0.25, 0.3, 0.5, 0.25 })
        end
        return
      end

      local run, reason = resolve_run_local(args, "active", "Stop Swarm Run", true, false)
      if run == nil then
        if reason == "empty" then error("agent-swarm: no active swarm runs to stop.", 0) end
        return
      end

      local stop_args = { "stop", "--run", run.run_id, "--json" }
      if close_panes then stop_args[#stop_args + 1] = "--close-rex-panes" end
      local _, err = run_local(unpack_tbl(stop_args))
      if err ~= nil then
        error("agent-swarm: stop failed: " .. tostring(err), 0)
      end
    end,
  })

  -- Optional 0-Token Event Watchdog (opt-in via `setup({ watch = true })`)
  -- Rex 1.0.x only runs `rex.on` handlers inside `rex do` scripts and logs a
  -- warning when registered in `init.lua`. Keep it opt-in so `rex config check`
  -- stays warning-free until Rex enables `rex.on` in `init.lua`.
  if opts.watch == true and type(rex.on) == "function" then
    local block_cache = {}
    local cache_updated_at = 0
    local CACHE_TTL_SEC = 5

    local function refresh_block_cache(force)
      local now = os.time()
      if not force and (now - cache_updated_at) < CACHE_TTL_SEC then
        return
      end
      cache_updated_at = now
      local runs = run_json("runs", "--status", "active", "--limit", "10", "--json")
      local fresh = {}
      if type(runs) == "table" then
        for _, r in ipairs(runs) do
          if type(r.run_id) == "string" and r.run_id ~= "" then
            local roster = run_json("roster", "list", "--run", r.run_id, "--json")
            if type(roster) == "table" and type(roster.members) == "table" then
              for _, m in ipairs(roster.members) do
                if type(m.rex_block_id) == "string" and m.rex_block_id ~= "" and m.id ~= "coordinator" then
                  fresh[m.rex_block_id] = {
                    run_id = r.run_id,
                    member_id = m.id,
                    status = m.status,
                  }
                end
              end
            end
          end
        end
      end
      block_cache = fresh
    end

    local function lookup_worker(ctx)
      if ctx == nil or ctx.server ~= nil or type(ctx.block_id) ~= "string" or ctx.block_id == "" then
        return nil
      end
      refresh_block_cache(false)
      return block_cache[ctx.block_id]
    end

    local function sync_worker(entry, new_status, monitor_body)
      if new_status and new_status ~= entry.status then
        local _, err = run_local("roster", "update", "--run", entry.run_id,
          "--id", entry.member_id, "--status", new_status, "--json")
        if err == nil then
          entry.status = new_status
        else
          log_msg("warn", "watchdog roster update failed: " .. tostring(err))
        end
      end
      if monitor_body and monitor_body ~= "" then
        local _, err = run_local("post", "--run", entry.run_id,
          "--from", entry.member_id, "--to", "coordinator",
          "--tag", "monitor", "--json", "--", monitor_body)
        if err ~= nil then
          log_msg("warn", "watchdog monitor post failed: " .. tostring(err))
        end
      end
    end

    rex.on("terminal.child_exited", function(ctx, ev)
      local entry = lookup_worker(ctx)
      if entry == nil then return end
      local code = (ev and ev.exit_code) or -1
      if code ~= 0 then
        sync_worker(entry, "error", string.format(
          "worker @%s exited unexpectedly (code %s)%s",
          entry.member_id, tostring(code),
          ev and ev.error and (" — " .. tostring(ev.error)) or ""
        ))
      elseif entry.status == "working" then
        sync_worker(entry, "done", string.format("worker @%s finished (exit 0)", entry.member_id))
      end
    end)

    rex.on("terminal.program_status_changed", function(ctx, ev)
      local entry = lookup_worker(ctx)
      if entry == nil then return end
      local state = ev and ev.record and ev.record.state
      if state ~= "working" and state ~= "done" and state ~= "blocked" and state ~= "error" then
        return
      end
      if state == entry.status then return end
      local body = nil
      if state == "blocked" or state == "error" then
        body = string.format(
          "worker @%s is now %s%s%s",
          entry.member_id, state,
          ev.record.kind and (" [" .. tostring(ev.record.kind) .. "]") or "",
          ev.record.msg and (" — " .. tostring(ev.record.msg)) or ""
        )
      end
      sync_worker(entry, state, body)
    end)
  end
end

return M
