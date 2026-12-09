-- swarm-watch.lua — agent-swarm watchdog for Rex (Lua 5.1)
-- Load with: rex do rex/swarm-watch.lua run_id="<RUN_ID>"
-- Watches terminal.child_exited and terminal.program_status_changed events
-- for swarm workers and syncs status back to the roster + board via swarmctl.
--
-- Rex Lua API facts this script relies on:
--   * handlers receive (ctx, ev); ctx.block_id identifies the source block
--   * rex.exec(argv_table) runs synchronously and returns (res, err)
--     with res.ok / res.stdout / res.stderr
--   * rex.json.decode(text) parses JSON
--   * rex.log(msg) writes to the Rex log

local function log(msg)
  rex.log("[swarm-watch] " .. msg)
end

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

local function resolve_initial_run_id()
  local args = rex.args or {}
  if args.run_id and args.run_id ~= "" then return args.run_id end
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

-- Pin the run id once at startup so later swarm runs cannot make this watcher
-- drift onto a different board mid-watch.
local RUN_ID = resolve_initial_run_id()

local function active_run()
  return RUN_ID
end

-- Look up the swarm member owning ctx.block_id by reading the roster.
-- Returns member table or nil when the block is not a swarm member
-- (non-swarm blocks are ignored entirely).
local function member_for_block(run_id, block_id)
  if not block_id or block_id == "" then return nil end
  local res, err = rex.exec({ swarmctl_bin(), "roster", "list", "--run", run_id, "--json" })
  if not res or not res.ok then
    log("roster list failed: " .. tostring(err or (res and res.stderr)))
    return nil
  end
  local ok, roster = pcall(rex.json.decode, res.stdout)
  if not ok or not roster or not roster.members then return nil end
  for _, m in ipairs(roster.members) do
    if m.rex_block_id == block_id then
      return m
    end
  end
  return nil
end

local function set_status(run_id, id, status)
  local res, err = rex.exec({ swarmctl_bin(), "roster", "update", "--run", run_id,
    "--id", id, "--status", status, "--json" })
  if not res or not res.ok then
    log("roster update failed: " .. tostring(err or (res and res.stderr)))
  end
end

local function post_monitor(run_id, from, body)
  local res, err = rex.exec({ swarmctl_bin(), "post", "--run", run_id,
    "--from", from or "monitor", "--to", "coordinator",
    "--tag", "monitor", "--json", "--", body })
  if not res or not res.ok then
    log("monitor post failed: " .. tostring(err or (res and res.stderr)))
  end
end

rex.on("terminal.child_exited", function(ctx, ev)
  local run_id = active_run()
  if not run_id then return end
  local m = member_for_block(run_id, ctx and ctx.block_id)
  if not m then return end -- not a swarm block
  local code = (ev and ev.exit_code) or -1
  if code ~= 0 then
    log(string.format("child exited unexpectedly (code %s) id=%s", tostring(code), m.id))
    set_status(run_id, m.id, "error")
    post_monitor(run_id, m.id, string.format(
      "worker @%s exited unexpectedly (code %s)%s",
      m.id, tostring(code),
      ev and ev.error and (" — " .. tostring(ev.error)) or ""))
  elseif m.status == "working" then
    -- clean exit while still marked working -> done
    log(string.format("child exited cleanly id=%s", m.id))
    set_status(run_id, m.id, "done")
    post_monitor(run_id, m.id, string.format("worker @%s finished (exit 0)", m.id))
  end
end)

rex.on("terminal.program_status_changed", function(ctx, ev)
  local run_id = active_run()
  if not run_id then return end
  if not (ev and ev.record and ev.record.state) then return end
  local m = member_for_block(run_id, ctx and ctx.block_id)
  if not m then return end
  local state = ev.record.state
  local mapped = nil
  if state == "working" then mapped = "working"
  elseif state == "done" then mapped = "done"
  elseif state == "blocked" then mapped = "blocked"
  elseif state == "error" then mapped = "error"
  end
  if not mapped or mapped == m.status then return end
  log(string.format("program status changed id=%s state=%s", m.id, state))
  set_status(run_id, m.id, mapped)
  if mapped == "blocked" or mapped == "error" then
    post_monitor(run_id, m.id, string.format(
      "worker @%s is now %s%s%s",
      m.id, mapped,
      ev.record.kind and (" [" .. tostring(ev.record.kind) .. "]") or "",
      ev.record.msg and (" — " .. tostring(ev.record.msg)) or ""))
  end
end)

log("swarm-watch loaded for run " .. tostring(active_run()))
