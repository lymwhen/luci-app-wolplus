module("luci.controller.wolplus", package.seeall)
local x = luci.model.uci.cursor()

local function auth_hdr(token)
    -- shell-safe single-quoted Authorization header for curl
    if token and token ~= "" then
        local safe = tostring(token):gsub("'", "'\\''")
        return "-H '" .. "Authorization: Bearer " .. safe .. "' "
    end
    return ""
end

function index()
    if not nixio.fs.access("/etc/config/wolplus") then return end
    entry({"admin", "services", "wolplus"}, template("wolplus/index"), _("Wake on LAN"), 95).dependent = true
    entry({"admin", "services", "wolplus", "awake"}, post("awake")).leaf = true
    entry({"admin", "services", "wolplus", "status"}, post("status")).leaf = true
    entry({"admin", "services", "wolplus", "status_all"}, post("status_all")).leaf = true
    entry({"admin", "services", "wolplus", "shutdown"}, post("shutdown")).leaf = true
    entry({"admin", "services", "wolplus", "add"}, post("add")).leaf = true
    entry({"admin", "services", "wolplus", "delete"}, post("delete")).leaf = true
    entry({"admin", "services", "wolplus", "move_up"}, post("move_up")).leaf = true
    entry({"admin", "services", "wolplus", "move_down"}, post("move_down")).leaf = true
    entry({"admin", "services", "wolplus", "set_token"}, post("set_token")).leaf = true
    entry({"admin", "services", "wolplus", "get_rapi_token"}, call("get_rapi_token")).leaf = true
    entry({"admin", "services", "wolplus", "set_rapi_token"}, post("set_rapi_token")).leaf = true
end

function awake(sections)
    local lan = sections and x:get("wolplus", sections, "maceth")
    local mac = sections and x:get("wolplus", sections, "macaddr")
    if not lan or not mac then
        luci.http.prepare_content("application/json")
        luci.http.write_json({success = false, message = "Unknown device"})
        return
    end
    local cmd = "/usr/bin/etherwake -D -i " .. lan .. " -b " .. mac .. " 2>&1"
    local p = io.popen(cmd)
    local msg = ""
    if p then
        while true do
            local l = p:read("*l")
            if l then
                if #l > 100 then l = l:sub(1, 100) .. "..." end
                msg = msg .. l
            else
                break
            end
        end
        p:close()
    end
    luci.http.prepare_content("application/json")
    luci.http.write_json({data = msg})
end

function status_all()
    local result = {}
    x:foreach("wolplus", "macclient", function(s)
        local ip = s.ipaddr
        if ip and ip ~= "" then
            local cmd = "curl -s -m 2 " .. auth_hdr(s.token) .. "http://" .. ip .. ":32249/api/v1/status 2>/dev/null"
            local p = io.popen(cmd)
            local resp = ""
            if p then
                resp = p:read("*a") or ""
                p:close()
            end
            local online = false
            if resp ~= "" and resp:find('"online":true', 1, true) then
                online = true
            end
            local entry = {section = s['.name'], online = online}
            if resp:find('"unauthorized"', 1, true) then
                entry.error = "unauthorized"
            end
            result[#result + 1] = entry
        end
    end)
    luci.http.prepare_content("application/json")
    luci.http.write_json(result)
end

function status(sections)
    local ip = x:get("wolplus", sections, "ipaddr")
    local tok = x:get("wolplus", sections, "token") or ""
    if not ip or ip == "" then
        luci.http.prepare_content("application/json")
        luci.http.write_json({online = false, error = "No IP configured"})
        return
    end
    local cmd = "curl -s -m 2 " .. auth_hdr(tok) .. "http://" .. ip .. ":32249/api/v1/status 2>/dev/null"
    local p = io.popen(cmd)
    local result = ""
    if p then
        result = p:read("*a") or ""
        p:close()
    end
    luci.http.prepare_content("application/json")
    if result ~= "" then
        luci.http.write(result)
    else
        luci.http.write_json({online = false})
    end
end

function shutdown(sections)
    local ip = x:get("wolplus", sections, "ipaddr")
    local tok = x:get("wolplus", sections, "token") or ""
    if not ip or ip == "" then
        luci.http.prepare_content("application/json")
        luci.http.write_json({success = false, message = "No IP configured"})
        return
    end
    local cmd = "curl -s -m 5 -X POST " .. auth_hdr(tok) .. "http://" .. ip .. ":32249/api/v1/shutdown 2>/dev/null"
    local p = io.popen(cmd)
    local result = ""
    if p then
        result = p:read("*a") or ""
        p:close()
    end
    luci.http.prepare_content("application/json")
    if result ~= "" then
        luci.http.write(result)
    else
        luci.http.write_json({success = false, message = "No response from agent"})
    end
end

function add()
    local name  = luci.http.formvalue("name")
    local mac   = luci.http.formvalue("macaddr")
    local eth   = luci.http.formvalue("maceth")
    local ip    = luci.http.formvalue("ipaddr")

    if not name or name == "" then
        luci.http.prepare_content("application/json")
        luci.http.write_json({success = false, message = "Name is required"})
        return
    end
    if not mac or mac == "" then
        luci.http.prepare_content("application/json")
        luci.http.write_json({success = false, message = "MAC address is required"})
        return
    end
    if not eth or eth == "" then
        luci.http.prepare_content("application/json")
        luci.http.write_json({success = false, message = "Network interface is required"})
        return
    end

    local section = x:add("wolplus", "macclient")
    x:set("wolplus", section, "name", name)
    x:set("wolplus", section, "macaddr", mac:upper())
    x:set("wolplus", section, "maceth", eth)
    if ip and ip ~= "" then
        x:set("wolplus", section, "ipaddr", ip)
    end
    local atok = luci.http.formvalue("agent_token") or ""
    atok = atok:gsub("%s", "")
    if atok ~= "" then
        x:set("wolplus", section, "token", atok)
    end
    -- auto-assign order = max + 1
    local max_order = 0
    x:foreach("wolplus", "macclient", function(s)
        local o = tonumber(s.order) or 0
        if o > max_order then max_order = o end
    end)
    x:set("wolplus", section, "order", max_order + 1)
    x:save("wolplus")
    x:commit("wolplus")

    luci.http.prepare_content("application/json")
    luci.http.write_json({success = true, section = section, name = name, ipaddr = ip})
end

function delete(sections)
    x:delete("wolplus", sections)
    x:save("wolplus")
    x:commit("wolplus")
    luci.http.prepare_content("application/json")
    luci.http.write_json({success = true})
end

function move_up(sections)
    local cur = tonumber(x:get("wolplus", sections, "order")) or 0
    local prev_section, prev_order = nil, -1
    x:foreach("wolplus", "macclient", function(s)
        local o = tonumber(s.order) or 0
        if o < cur and o > prev_order and s['.name'] ~= sections then
            prev_order = o; prev_section = s['.name']
        end
    end)
    if prev_section then
        x:set("wolplus", sections, "order", prev_order)
        x:set("wolplus", prev_section, "order", cur)
        x:save("wolplus"); x:commit("wolplus")
    end
    luci.http.prepare_content("application/json")
    luci.http.write_json({success = true})
end

function move_down(sections)
    local cur = tonumber(x:get("wolplus", sections, "order")) or 0
    local next_section, next_order = nil, math.huge
    x:foreach("wolplus", "macclient", function(s)
        local o = tonumber(s.order) or 0
        if o > cur and o < next_order and s['.name'] ~= sections then
            next_order = o; next_section = s['.name']
        end
    end)
    if next_section then
        x:set("wolplus", sections, "order", next_order)
        x:set("wolplus", next_section, "order", cur)
        x:save("wolplus"); x:commit("wolplus")
    end
    luci.http.prepare_content("application/json")
    luci.http.write_json({success = true})
end

function set_token(sections)
    local tok = luci.http.formvalue("agent_token") or ""
    tok = tok:gsub("%s", "")
    if tok ~= "" then
        x:set("wolplus", sections, "token", tok)
    elseif x:get("wolplus", sections, "token") then
        -- clearing an already empty option is a no-op; uci has no "del", only "delete"
        x:delete("wolplus", sections, "token")
    end
    x:save("wolplus"); x:commit("wolplus")
    luci.http.prepare_content("application/json")
    luci.http.write_json({success = true})
end

function get_rapi_token()
    local tok = x:get("wolplus", "main", "rtoken") or ""
    luci.http.prepare_content("application/json")
    luci.http.write_json({rtoken = tok})
end

function set_rapi_token()
    local tok = (luci.http.formvalue("rtoken") or ""):gsub("^%s+", ""):gsub("%s+$", "")
    if not x:get("wolplus", "main", "rtoken") and not x:get("wolplus", "main") then
        x:set("wolplus", "main", "api")
    end
    if tok ~= "" then
        x:set("wolplus", "main", "rtoken", tok)
    elseif x:get("wolplus", "main", "rtoken") then
        x:delete("wolplus", "main", "rtoken")
    end
    x:save("wolplus"); x:commit("wolplus")
    luci.http.prepare_content("application/json")
    luci.http.write_json({success = true})
end
