-- MoonCast Desktop built-in cinema OSC & control drawer for mpv
-- 1:1 PC Web PreviewTheater aesthetics (neutral frosted glass + pure white + #0A84FF active).
-- Note: ASS color format is &HBBGGRR& (BGR order).
-- Zero skip-intro / skip-outro logic by design.

local mp = require("mp")
local msg = require("mp.msg")
local utils = require("mp.utils")
local assdraw = require("mp.assdraw")

local overlay = mp.create_osd_overlay("ass-events")
local IS_WIN = (package.config:sub(1, 1) == "\\")
local UI_FONT = IS_WIN and "Microsoft YaHei UI" or "PingFang SC"
local ui_scale = 1.0

if not IS_WIN then
    -- Prevent macOS Cocoa window-dragging from hijacking MBTN_LEFT clicks on OSC buttons/menus
    mp.set_property_bool("window-dragging", false)
end

local function S(n)
    return math.floor(n * ui_scale + 0.5)
end

-- Verified BGR palette (ASS &HBBGGRR&)
local C = {
    WHITE        = "FFFFFF",
    SOFT_WHITE   = "F9F5F1", -- #F1F5F9
    SILVER       = "E1D5CB", -- #CBD5E1
    MUTED        = "B8A394", -- #94A3B8
    TOP_BG       = "000000", -- scrim black
    CARD_BG      = "181210", -- translucent dark glass
    PILL_BG      = "FFFFFF", -- translucent white hover/tile
    PILL_HOVER   = "FFFFFF",
    BLUE         = "EB6325", -- #2563EB moon_blue (BGR)
    SKY          = "F8BD38", -- #38BDF8 moon_cyan (BGR)
    EMERALD      = "99D334", -- #34D399 (BGR)
    RED          = "4444EF", -- #EF4444
}

local state = {
    title = "",
    episodeName = "",
    currentIndex = 0,
    activeQuality = "original",
    isOriginal = true,
    proxySpeedBps = 0,
    episodes = {},
    qualities = {},
    onlineSubs = {},
    cachedSubs = {},
    onlineSearchDone = false,
    onlineSearchError = "",
    drawer = nil, -- nil | "episodes" | "qualities" | "audio" | "sub" | "speed"
    subTab = "tracks", -- "tracks" | "online" | "adjust"
    drawerScroll = 0,
    episodePage = 1,
    episodePageSize = 40,
    episodePageAuto = true,
    telemetryOpen = false,
    aspectMode = 1, -- 1: 原始, 2: 16:9, 3: 4:3, 4: 铺满, 5: 拉伸
    visible = true,
    hideTimer = nil,
    hoverX = -1,
    hoverY = -1,
    draggingSeek = false,
    draggingVol = false,
    btnAnchors = {},
    hitBoxes = {},
    statusToast = nil,
    toastTimer = nil,
    loading = true,
    loadingText = "正在初始化播放…",
    resetPosPending = false,
    spinnerTimer = nil,
}

local SPEEDS = { 0.5, 0.75, 1.0, 1.25, 1.5, 2.0 }
local ASPECT_MODES = {
    { label = "原始", toast = "画面比例: 原始比例", keepaspect = "yes", panscan = 0.0, override = "no",   zoom = 0.0 },
    { label = "16:9", toast = "画面比例: 16:9",     keepaspect = "yes", panscan = 0.0, override = "16:9", zoom = 0.0 },
    { label = "4:3",  toast = "画面比例: 4:3",      keepaspect = "yes", panscan = 0.0, override = "4:3",  zoom = 0.0 },
    { label = "铺满", toast = "画面比例: 铺满屏幕", keepaspect = "yes", panscan = 1.0, override = "no",   zoom = 0.0 },
    { label = "拉伸", toast = "画面比例: 拉伸铺满", keepaspect = "no",  panscan = 0.0, override = "no",   zoom = 0.0 },
}

local function clamp(v, lo, hi)
    if v < lo then return lo end
    if v > hi then return hi end
    return v
end

local function fmt_time(sec)
    if not sec or sec < 0 then sec = 0 end
    sec = math.floor(sec)
    local h = math.floor(sec / 3600)
    local m = math.floor((sec % 3600) / 60)
    local s = sec % 60
    if h > 0 then
        return string.format("%d:%02d:%02d", h, m, s)
    end
    return string.format("%02d:%02d", m, s)
end

local function fmt_speed(bps)
    if not bps or bps <= 0 then return "" end
    if bps >= 1024 * 1024 then
        return string.format("%.1f MB/s", bps / (1024 * 1024))
    end
    return string.format("%d KB/s", math.floor(bps / 1024))
end

local function live_speed_bps()
    local spd = tonumber(state.proxySpeedBps) or 0
    if spd > 0 then return spd end
    -- Assign to a local variable first so Lua discards mp.get_property_number's
    -- second error-string return value before passing it into tonumber().
    local cache_spd = mp.get_property_number("cache-speed", 0)
    return tonumber(cache_spd) or 0
end

local function esc_ass(str)
    if not str then return "" end
    return tostring(str):gsub("\\", "\\\\"):gsub("{", "\\{"):gsub("}", "\\}")
end

local function utf8_truncate(str, max_chars)
    if not str then return "" end
    local s = tostring(str)
    local count = 0
    local i = 1
    local len = #s
    while i <= len do
        local b = string.byte(s, i)
        local char_len = 1
        if b >= 240 then char_len = 4
        elseif b >= 224 then char_len = 3
        elseif b >= 192 then char_len = 2 end
        count = count + 1
        if count > max_chars then
            return string.sub(s, 1, i - 1) .. "..."
        end
        i = i + char_len
    end
    return s
end

local function show_toast(msg)
    state.statusToast = msg
    if state.toastTimer then state.toastTimer:kill() end
    state.toastTimer = mp.add_timeout(2.2, function()
        state.statusToast = nil
        render()
    end)
    render()
end

local function add_hitbox(id, x1, y1, x2, y2, on_down, on_move, on_up)
    table.insert(state.hitBoxes, {
        id = id,
        x1 = x1, y1 = y1, x2 = x2, y2 = y2,
        on_down = on_down,
        on_move = on_move,
        on_up = on_up,
    })
end

local function is_hovered(x1, y1, x2, y2)
    return state.hoverX >= x1 and state.hoverX <= x2 and state.hoverY >= y1 and state.hoverY <= y2
end

local function draw_rect(ass, x, y, w, h, color_hex, alpha_hex, radius)
    ass:new_event()
    ass:pos(0, 0)
    ass:append(string.format("{\\an7\\bord0\\shad0\\1c&H%s&\\1a&H%s&}", color_hex, alpha_hex))
    ass:draw_start()
    if radius and radius > 0 then
        ass:round_rect_cw(x, y, x + w, y + h, radius)
    else
        ass:rect_cw(x, y, x + w, y + h)
    end
    ass:draw_stop()
end

local function draw_vertical_gradient(ass, x, y, w, h, color_hex, alpha_top, alpha_bottom, steps)
    steps = steps or 20
    if h <= 0 or w <= 0 or steps <= 0 then return end
    for i = 1, steps do
        local y0 = math.floor(y + (i - 1) * h / steps)
        local y1 = math.floor(y + i * h / steps)
        local sh = y1 - y0
        if sh > 0 then
            local t = (i - 0.5) / steps
            local ease = t * t * (3 - 2 * t)
            local a = clamp(math.floor(alpha_top + (alpha_bottom - alpha_top) * ease + 0.5), 0, 255)
            if a < 255 then
                draw_rect(ass, x, y0, w, sh, color_hex, string.format("%02X", a), 0)
            end
        end
    end
end

local function draw_card(ass, x, y, w, h, color_hex, alpha_hex, radius, border_alpha)
    ass:new_event()
    ass:pos(0, 0)
    local ba = border_alpha or "D8"
    ass:append(string.format(
        "{\\an7\\bord1\\shad0\\1c&H%s&\\1a&H%s&\\3c&H%s&\\3a&H%s&}",
        color_hex, alpha_hex, C.WHITE, ba
    ))
    ass:draw_start()
    if radius and radius > 0 then
        ass:round_rect_cw(x, y, x + w, y + h, radius)
    else
        ass:rect_cw(x, y, x + w, y + h)
    end
    ass:draw_stop()
end

local function draw_circle(ass, cx, cy, r, color_hex, alpha_hex)
    draw_rect(ass, cx - r, cy - r, r * 2, r * 2, color_hex, alpha_hex or "00", r)
end

local function draw_text(ass, x, y, an, size, color_hex, text, bold)
    ass:new_event()
    ass:pos(x, y)
    local b = bold and "\\b1" or "\\b0"
    ass:append(string.format("{\\an%d\\fn%s\\fs%d\\bord0\\shad0\\1c&H%s&%s}%s",
        an, UI_FONT, S(size), color_hex, b, esc_ass(text)))
end

local function get_tracks(kind)
    local list = mp.get_property_native("track-list") or {}
    local out = {}
    for _, t in ipairs(list) do
        if t.type == kind then
            table.insert(out, t)
        end
    end
    return out
end

local function toggle_drawer(name)
    state.telemetryOpen = false
    if state.drawer == name then
        state.drawer = nil
    else
        state.drawer = name
        state.drawerScroll = 0
        if name == "episodes" and #state.episodes > 0 then
            local cur = clamp((state.currentIndex or 0) + 1, 1, #state.episodes)
            local is_grid = #state.episodes > 6
            if is_grid then
                local psize = math.max(1, state.episodePageSize or 40)
                state.episodePage = math.floor((cur - 1) / psize) + 1
                state.episodePageAuto = true
            else
                state.drawerScroll = math.max(0, cur - 2)
            end
        elseif name == "sub" and state.subTab == "online" and #state.onlineSubs == 0 then
            mp.commandv("script-message", "mc-action", "search_online_subs", "")
        end
    end
    render()
end

local function apply_aspect_mode(idx, with_toast)
    local m = ASPECT_MODES[idx] or ASPECT_MODES[1]
    mp.set_property("keepaspect", m.keepaspect)
    mp.set_property_number("panscan", m.panscan)
    mp.set_property("video-aspect-override", m.override)
    mp.set_property_number("video-zoom", m.zoom)
    if with_toast then
        show_toast(m.toast)
    end
end

local function cycle_aspect_mode()
    state.aspectMode = (state.aspectMode % #ASPECT_MODES) + 1
    apply_aspect_mode(state.aspectMode, true)
end

local function switch_to_episode_index(idx0)
    local total = #state.episodes
    if total == 0 then return end
    if idx0 < 0 then
        show_toast("已经是第一集")
        return
    end
    if idx0 >= total then
        show_toast("已经是最后一集")
        return
    end
    local ep = state.episodes[idx0 + 1]
    local ep_name = (ep and ep.name) or ("第 " .. (idx0 + 1) .. " 集")
    state.currentIndex = idx0
    state.episodeName = ep_name
    state.drawer = nil
    state.loading = true
    state.loadingText = "正在切换至 " .. ep_name
    state.resetPosPending = true
    if state.spinnerTimer then state.spinnerTimer:resume() end
    show_toast("正在切换至 " .. ep_name .. "…")
    mp.commandv("script-message", "mc-action", "switch_episode", tostring(idx0))
end

local function get_simple_drawer_items()
    local items = {}
    if state.drawer == "episodes" then
        for i, ep in ipairs(state.episodes) do
            local idx0 = i - 1
            local ep_label = ep.name or ("第 " .. i .. " 集")
            table.insert(items, {
                label = ep_label,
                active = (idx0 == state.currentIndex),
                action = function()
                    state.drawer = nil
                    if idx0 == (state.currentIndex or 0) then
                        show_toast("当前已在 " .. ep_label)
                        return
                    end
                    switch_to_episode_index(idx0)
                end
            })
        end
    elseif state.drawer == "qualities" then
        for _, q in ipairs(state.qualities) do
            table.insert(items, {
                label = q.label or q.id,
                active = (q.id == state.activeQuality),
                action = function()
                    mp.commandv("script-message", "mc-action", "switch_quality", tostring(q.id), tostring(q.url or ""))
                    state.drawer = nil
                    show_toast("正在切换画质: " .. (q.label or q.id))
                end
            })
        end
    elseif state.drawer == "audio" then
        local cur_aid = mp.get_property_number("aid", -1)
        for _, t in ipairs(get_tracks("audio")) do
            local name = t.title or t.lang or ("音轨 " .. tostring(t.id))
            if t.codec then name = name .. " (" .. string.upper(t.codec) .. ")" end
            table.insert(items, {
                label = name,
                active = (t.id == cur_aid),
                action = function()
                    mp.set_property_number("aid", t.id)
                    state.drawer = nil
                    show_toast("音轨: " .. name)
                end
            })
        end
    elseif state.drawer == "speed" then
        local cur = mp.get_property_number("speed", 1.0)
        for _, sp in ipairs(SPEEDS) do
            table.insert(items, {
                label = string.format("%.2gx", sp),
                active = (math.abs(cur - sp) < 0.05),
                action = function()
                    mp.set_property_number("speed", sp)
                    state.drawer = nil
                    show_toast(string.format("倍速 %.2gx", sp))
                end
            })
        end
    end
    return items
end

local function render_sub_popover(ass, dock_y, osd_w)
    local pw = S(336)
    local anchor = state.btnAnchors["sub"] or (osd_w - S(180))
    local px = clamp(anchor - pw / 2, S(14), osd_w - pw - S(14))

    local ph = S(290)
    if state.subTab == "adjust" then
        ph = S(246)
    end
    local py = math.max(S(52), dock_y - ph - S(10))
    ph = math.min(ph, dock_y - py - S(8))

    draw_card(ass, px, py, pw, ph, C.CARD_BG, "14", S(12), "D6")
    add_hitbox("popover_bg", px, py, px + pw, py + ph, function() end)

    draw_text(ass, px + S(14), py + S(18), 4, 14, C.WHITE, "多轨道字幕", true)
    local close_x1, close_y1, close_x2, close_y2 = px + pw - S(36), py + S(6), px + pw - S(8), py + S(30)
    draw_text(ass, px + pw - S(22), py + S(18), 5, 14, is_hovered(close_x1, close_y1, close_x2, close_y2) and C.WHITE or C.MUTED, "×", true)
    add_hitbox("sub_close", close_x1, close_y1, close_x2, close_y2, function()
        state.drawer = nil
        render()
    end)

    local tab_y = py + S(34)
    local tab_w = (pw - S(28)) / 3
    draw_rect(ass, px + S(14), tab_y, pw - S(28), S(28), C.PILL_BG, "E6", S(8))
    local tabs = {
        { id = "tracks", label = "轨道" },
        { id = "online", label = "在线搜" },
        { id = "adjust", label = "调整" },
    }
    for idx, tb in ipairs(tabs) do
        local tx = px + S(14) + (idx - 1) * tab_w
        local active = (state.subTab == tb.id)
        if active then
            draw_rect(ass, tx + S(2), tab_y + S(2), tab_w - S(4), S(24), C.BLUE, "14", S(6))
        end
        draw_text(ass, tx + tab_w / 2, tab_y + S(14), 5, 12, active and C.WHITE or C.SILVER, tb.label, active)
        add_hitbox("sub_tab_" .. tb.id, tx, tab_y, tx + tab_w, tab_y + S(28), function()
            state.subTab = tb.id
            state.drawerScroll = 0
            if tb.id == "online" and #state.onlineSubs == 0 then
                mp.commandv("script-message", "mc-action", "search_online_subs", "")
            end
            render()
        end)
    end

    local body_y = tab_y + S(38)
    local body_h = (py + ph) - body_y - S(10)

    if state.subTab == "tracks" then
        local rows = {}
        local cur_sid = mp.get_property_number("sid", -1)
        table.insert(rows, {
            label = "关闭字幕",
            tag = (not cur_sid or cur_sid <= 0) and "当前" or "",
            active = (not cur_sid or cur_sid <= 0),
            action = function()
                mp.set_property("sid", "no")
                state.drawer = nil
                show_toast("已关闭字幕")
            end
        })
        for _, t in ipairs(get_tracks("sub")) do
            local name = t.title or t.lang or ("内嵌字幕 " .. tostring(t.id))
            table.insert(rows, {
                label = name,
                tag = t.external and "外挂" or "内嵌",
                active = (t.id == cur_sid),
                action = function()
                    mp.set_property_number("sid", t.id)
                    state.drawer = nil
                    show_toast("字幕: " .. name)
                end
            })
        end
        for _, rec in ipairs(state.cachedSubs) do
            table.insert(rows, {
                label = rec.subtitle_name or "历史匹配字幕",
                tag = "推荐",
                active = false,
                action = function()
                    mp.commandv("script-message", "mc-action", "load_cached_sub", tostring(rec.id))
                    state.drawer = nil
                    show_toast("正在加载推荐字幕...")
                end
            })
        end

        local list_h = body_h - S(38)
        local max_rows = math.max(2, math.floor(list_h / S(34)))
        local start_i = clamp(state.drawerScroll + 1, 1, math.max(1, #rows - max_rows + 1))
        local end_i = math.min(#rows, start_i + max_rows - 1)
        local ry = body_y
        for i = start_i, end_i do
            local r = rows[i]
            local hov = is_hovered(px + S(12), ry, px + pw - S(12), ry + S(30))
            local bg = r.active and C.BLUE or (hov and C.PILL_HOVER or C.PILL_BG)
            draw_rect(ass, px + S(12), ry, pw - S(24), S(30), bg, r.active and "14" or (hov and "C8" or "E8"), S(8))
            draw_text(ass, px + S(22), ry + S(15), 4, 12, C.WHITE, utf8_truncate(r.label, 24), r.active)
            if r.tag ~= "" then
                draw_text(ass, px + pw - S(22), ry + S(15), 6, 10, r.active and C.WHITE or C.MUTED, r.tag, false)
            end
            add_hitbox("sub_row_" .. i, px + S(12), ry, px + pw - S(12), ry + S(30), r.action)
            ry = ry + S(34)
        end

        local act_y = py + ph - S(40)
        local hov_act = is_hovered(px + S(12), act_y, px + pw - S(12), act_y + S(30))
        draw_rect(ass, px + S(12), act_y, pw - S(24), S(30), C.BLUE, hov_act and "00" or "18", S(8))
        draw_text(ass, px + pw / 2, act_y + S(15), 5, 12, C.WHITE, "手动搜索在线字幕 / 上传本地字幕", true)
        add_hitbox("sub_open_search", px + S(12), act_y, px + pw - S(12), act_y + S(30), function()
            state.drawer = nil
            mp.commandv("script-message", "mc-action", "open_subtitle_search", "")
            render()
        end)

    elseif state.subTab == "online" then
        local btn_w = pw - S(104)
        local hov_man = is_hovered(px + S(12), body_y, px + S(12) + btn_w, body_y + S(30))
        draw_rect(ass, px + S(12), body_y, btn_w, S(30), C.BLUE, hov_man and "00" or "18", S(8))
        draw_text(ass, px + S(12) + btn_w / 2, body_y + S(15), 5, 12, C.WHITE, "手动输入关键词 / 本地字幕", true)
        add_hitbox("sub_manual_search", px + S(12), body_y, px + S(12) + btn_w, body_y + S(30), function()
            state.drawer = nil
            mp.commandv("script-message", "mc-action", "open_subtitle_search", "")
            render()
        end)

        local ref_x = px + S(12) + btn_w + S(6)
        local ref_w = pw - S(24) - btn_w - S(6)
        local hov_ref = is_hovered(ref_x, body_y, ref_x + ref_w, body_y + S(30))
        draw_rect(ass, ref_x, body_y, ref_w, S(30), hov_ref and C.PILL_HOVER or C.PILL_BG, hov_ref and "C8" or "E8", S(8))
        draw_text(ass, ref_x + ref_w / 2, body_y + S(15), 5, 12, C.WHITE, "刷新匹配", false)
        add_hitbox("sub_refresh", ref_x, body_y, ref_x + ref_w, body_y + S(30), function()
            state.onlineSearchDone = false
            state.onlineSearchError = ""
            mp.commandv("script-message", "mc-action", "search_online_subs", "")
            show_toast("正在匹配在线字幕...")
        end)

        local list_y = body_y + S(38)
        local list_h = (py + ph) - list_y - S(8)
        if #state.onlineSubs == 0 then
            local hint = state.onlineSearchError ~= "" and ("匹配失败: " .. utf8_truncate(state.onlineSearchError, 24))
                or (state.onlineSearchDone and "未自动匹配到字幕，请点上方“手动输入关键词”" or "正在自动搜索匹配字幕...")
            draw_text(ass, px + pw / 2, list_y + list_h / 2, 5, 12, C.MUTED, hint, false)
        else
            local max_rows = math.max(2, math.floor(list_h / S(34)))
            local start_i = clamp(state.drawerScroll + 1, 1, math.max(1, #state.onlineSubs - max_rows + 1))
            local end_i = math.min(#state.onlineSubs, start_i + max_rows - 1)
            local ry = list_y
            for i = start_i, end_i do
                local s = state.onlineSubs[i]
                local hov = is_hovered(px + S(12), ry, px + pw - S(12), ry + S(30))
                draw_rect(ass, px + S(12), ry, pw - S(24), S(30), hov and C.PILL_HOVER or C.PILL_BG, hov and "C8" or "E8", S(8))
                draw_text(ass, px + S(22), ry + S(15), 4, 12, C.WHITE, utf8_truncate(s.name or "在线字幕", 22), false)
                local tag = string.upper(s.ext or "SRT")
                draw_text(ass, px + pw - S(22), ry + S(15), 6, 10, C.SKY, tag, false)
                add_hitbox("online_sub_" .. i, px + S(12), ry, px + pw - S(12), ry + S(30), function()
                    local json_str = utils.format_json(s)
                    mp.commandv("script-message", "mc-action", "adopt_online_sub", json_str)
                    state.drawer = nil
                    show_toast("正在下载并挂载字幕...")
                end)
                ry = ry + S(34)
            end
        end

    elseif state.subTab == "adjust" then
        local delay = mp.get_property_number("sub-delay", 0.0) or 0.0
        draw_text(ass, px + S(14), body_y + S(10), 4, 12, C.SILVER, string.format("时间轴偏移：%+.1fs", delay), false)
        local off_y = body_y + S(24)
        local bw3 = (pw - S(24) - S(12)) / 3
        local off_btns = {
            { lbl = "-0.5s", fn = function() mp.set_property_number("sub-delay", delay - 0.5); render() end },
            { lbl = "归零",  fn = function() mp.set_property_number("sub-delay", 0.0); render() end },
            { lbl = "+0.5s", fn = function() mp.set_property_number("sub-delay", delay + 0.5); render() end },
        }
        for i, ob in ipairs(off_btns) do
            local bx = px + S(12) + (i - 1) * (bw3 + S(6))
            local hov = is_hovered(bx, off_y, bx + bw3, off_y + S(28))
            draw_rect(ass, bx, off_y, bw3, S(28), hov and C.PILL_HOVER or C.PILL_BG, hov and "C8" or "E8", S(8))
            draw_text(ass, bx + bw3 / 2, off_y + S(14), 5, 12, C.WHITE, ob.lbl, false)
            add_hitbox("sub_off_" .. i, bx, off_y, bx + bw3, off_y + S(28), ob.fn)
        end

        local cur_scale = mp.get_property_number("sub-scale", 1.0) or 1.0
        draw_text(ass, px + S(14), off_y + S(44), 4, 12, C.SILVER, string.format("字幕字号：%.2fx", cur_scale), false)
        local sz_y = off_y + S(58)
        local bw4 = (pw - S(24) - S(18)) / 4
        local sz_opts = {
            { lbl = "小", val = 0.8 },
            { lbl = "标准", val = 1.0 },
            { lbl = "大", val = 1.25 },
            { lbl = "特大", val = 1.5 },
        }
        for i, so in ipairs(sz_opts) do
            local bx = px + S(12) + (i - 1) * (bw4 + S(6))
            local active = math.abs(cur_scale - so.val) < 0.08
            local hov = is_hovered(bx, sz_y, bx + bw4, sz_y + S(28))
            draw_rect(ass, bx, sz_y, bw4, S(28), active and C.BLUE or (hov and C.PILL_HOVER or C.PILL_BG), active and "14" or (hov and "C8" or "E8"), S(8))
            draw_text(ass, bx + bw4 / 2, sz_y + S(14), 5, 12, C.WHITE, so.lbl, active)
            add_hitbox("sub_sz_" .. i, bx, sz_y, bx + bw4, sz_y + S(28), function()
                mp.set_property_number("sub-scale", so.val)
                mp.commandv("script-message", "mc-action", "save_sub_scale", tostring(so.val))
                render()
            end)
        end

        local cur_pos = mp.get_property_number("sub-pos", 100) or 100
        draw_text(ass, px + S(14), sz_y + S(44), 4, 12, C.SILVER, string.format("底部位置：%d%%", cur_pos), false)
        local pos_y = sz_y + S(58)
        local pos_btns = {
            { lbl = "上移", fn = function() mp.set_property_number("sub-pos", clamp(cur_pos - 4, 60, 100)); render() end },
            { lbl = "默认", fn = function() mp.set_property_number("sub-pos", 100); render() end },
            { lbl = "下移", fn = function() mp.set_property_number("sub-pos", clamp(cur_pos + 4, 60, 100)); render() end },
        }
        for i, pb in ipairs(pos_btns) do
            local bx = px + S(12) + (i - 1) * (bw3 + S(6))
            local hov = is_hovered(bx, pos_y, bx + bw3, pos_y + S(28))
            draw_rect(ass, bx, pos_y, bw3, S(28), hov and C.PILL_HOVER or C.PILL_BG, hov and "C8" or "E8", S(8))
            draw_text(ass, bx + bw3 / 2, pos_y + S(14), 5, 12, C.WHITE, pb.lbl, false)
            add_hitbox("sub_pos_" .. i, bx, pos_y, bx + bw3, pos_y + S(28), pb.fn)
        end
    end
end

local function render_simple_popover(ass, dock_y, osd_w)
    local items = get_simple_drawer_items()
    local is_ep_grid = (state.drawer == "episodes" and #items > 6)
    local pw = S(is_ep_grid and 504 or ((state.drawer == "speed") and 156 or ((state.drawer == "qualities") and 228 or 300)))
    local anchor = state.btnAnchors[state.drawer] or (osd_w - pw / 2 - S(18))
    local px = clamp(anchor - pw / 2, S(14), osd_w - pw - S(14))

    if is_ep_grid then
        local cols = 5
        local gap = S(7)
        local pad_x = S(14)
        local cell_w = math.floor((pw - pad_x * 2 - gap * (cols - 1)) / cols)
        local cell_h = S(32)
        local row_step = cell_h + gap

        -- Reserve space for header + optional range tabs + optional footer pager so the popover stays compact.
        local avail_h = math.max(S(180), dock_y - S(72))
        local max_page_rows = clamp(math.floor((avail_h - S(116)) / row_step), 4, 8)
        local page_size = cols * max_page_rows
        state.episodePageSize = page_size
        local total_pages = math.max(1, math.ceil(#items / page_size))
        local cur_ep_idx = clamp((state.currentIndex or 0) + 1, 1, #items)
        local cur_ep_page = math.floor((cur_ep_idx - 1) / page_size) + 1

        if state.episodePageAuto then
            state.episodePage = cur_ep_page
            state.episodePageAuto = false
        end
        state.episodePage = clamp(state.episodePage or 1, 1, total_pages)

        local page_start = (state.episodePage - 1) * page_size + 1
        local page_end = math.min(#items, state.episodePage * page_size)
        local page_count = page_end - page_start + 1
        local visible_rows = math.min(max_page_rows, math.max(1, math.ceil(page_count / cols)))

        local has_pager = total_pages > 1
        local header_h = S(38)
        local tabs_h = has_pager and S(34) or 0
        local footer_h = has_pager and S(36) or S(10)
        local ph = header_h + tabs_h + visible_rows * row_step + footer_h
        local py = math.max(S(52), dock_y - ph - S(10))

        draw_card(ass, px, py, pw, ph, C.CARD_BG, "14", S(14), "D8")
        add_hitbox("popover_bg", px, py, px + pw, py + ph, function() end)

        -- Header: title + optional "定位当前" + close ×
        draw_text(ass, px + pad_x, py + S(20), 4, 14, C.WHITE, string.format("选集 (%d)", #state.episodes), true)
        local close_x1, close_y1, close_x2, close_y2 = px + pw - S(34), py + S(7), px + pw - S(8), py + S(31)
        draw_text(ass, px + pw - S(21), py + S(20), 5, 14, is_hovered(close_x1, close_y1, close_x2, close_y2) and C.WHITE or C.MUTED, "×", true)
        add_hitbox("ep_close", close_x1, close_y1, close_x2, close_y2, function()
            state.drawer = nil
            render()
        end)

        if has_pager then
            local loc_w, loc_h = S(66), S(24)
            local loc_x = close_x1 - loc_w - S(6)
            local loc_y = py + S(8)
            local on_cur = (state.episodePage == cur_ep_page)
            local hov_loc = is_hovered(loc_x, loc_y, loc_x + loc_w, loc_y + loc_h)
            draw_rect(ass, loc_x, loc_y, loc_w, loc_h, on_cur and C.BLUE or C.PILL_BG, on_cur and "30" or (hov_loc and "C0" or "E2"), S(6))
            draw_text(ass, loc_x + loc_w / 2, loc_y + loc_h / 2, 5, 11, on_cur and C.WHITE or C.SILVER, "定位当前", on_cur)
            add_hitbox("ep_locate_cur", loc_x, loc_y, loc_x + loc_w, loc_y + loc_h, function()
                state.episodePage = cur_ep_page
                render()
            end)

            -- Range tabs bar (up to 6 visible range pills; >6 pages adds ‹ / › tab window arrows)
            local tab_y = py + header_h
            local tab_h = S(26)
            local bar_x = px + pad_x
            local bar_w = pw - pad_x * 2
            local show_arrows = total_pages > 6
            local arrow_w = show_arrows and S(24) or 0
            local inner_x = bar_x + (show_arrows and (arrow_w + S(4)) or 0)
            local inner_w = bar_w - (show_arrows and (arrow_w * 2 + S(8)) or 0)
            local max_tabs = show_arrows and 5 or total_pages
            local tab_start = 1
            if show_arrows then
                tab_start = clamp(state.episodePage - math.floor(max_tabs / 2), 1, total_pages - max_tabs + 1)
            end
            local tab_end = math.min(total_pages, tab_start + max_tabs - 1)
            local tab_count = tab_end - tab_start + 1
            local tab_gap = S(5)
            local tab_w = math.floor((inner_w - tab_gap * (tab_count - 1)) / tab_count)

            if show_arrows then
                local can_l = state.episodePage > 1
                local hov_l = can_l and is_hovered(bar_x, tab_y, bar_x + arrow_w, tab_y + tab_h)
                draw_rect(ass, bar_x, tab_y, arrow_w, tab_h, C.PILL_BG, hov_l and "C0" or "E6", S(6))
                draw_text(ass, bar_x + arrow_w / 2, tab_y + tab_h / 2, 5, 13, can_l and C.WHITE or C.MUTED, "‹", true)
                if can_l then
                    add_hitbox("ep_tab_prev", bar_x, tab_y, bar_x + arrow_w, tab_y + tab_h, function()
                        state.episodePage = math.max(1, state.episodePage - 1)
                        render()
                    end)
                end

                local rx = bar_x + bar_w - arrow_w
                local can_r = state.episodePage < total_pages
                local hov_r = can_r and is_hovered(rx, tab_y, rx + arrow_w, tab_y + tab_h)
                draw_rect(ass, rx, tab_y, arrow_w, tab_h, C.PILL_BG, hov_r and "C0" or "E6", S(6))
                draw_text(ass, rx + arrow_w / 2, tab_y + tab_h / 2, 5, 13, can_r and C.WHITE or C.MUTED, "›", true)
                if can_r then
                    add_hitbox("ep_tab_next", rx, tab_y, rx + arrow_w, tab_y + tab_h, function()
                        state.episodePage = math.min(total_pages, state.episodePage + 1)
                        render()
                    end)
                end
            end

            for p = tab_start, tab_end do
                local ti = p - tab_start
                local tx = inner_x + ti * (tab_w + tab_gap)
                local p_from = (p - 1) * page_size + 1
                local p_to = math.min(#items, p * page_size)
                local active_p = (p == state.episodePage)
                local hov_p = is_hovered(tx, tab_y, tx + tab_w, tab_y + tab_h)
                local p_bg = active_p and C.BLUE or C.PILL_BG
                local p_alpha = active_p and "10" or (hov_p and "C2" or "E6")
                draw_rect(ass, tx, tab_y, tab_w, tab_h, p_bg, p_alpha, S(6))
                draw_text(ass, tx + tab_w / 2, tab_y + tab_h / 2, 5, 11, active_p and C.WHITE or C.SILVER, string.format("%d-%d", p_from, p_to), active_p)
                add_hitbox("ep_page_" .. p, tx, tab_y, tx + tab_w, tab_y + tab_h, function()
                    state.episodePage = p
                    render()
                end)
            end
        end

        -- Episode Grid for current page
        local ry = py + header_h + tabs_h
        for r = 0, visible_rows - 1 do
            for c = 0, cols - 1 do
                local idx = page_start + r * cols + c
                if idx <= page_end then
                    local item = items[idx]
                    local cx = px + pad_x + c * (cell_w + gap)
                    local hov = is_hovered(cx, ry, cx + cell_w, ry + cell_h)
                    local bg = item.active and C.BLUE or C.PILL_BG
                    local alpha = item.active and "08" or (hov and "C8" or "E4")
                    draw_rect(ass, cx, ry, cell_w, cell_h, bg, alpha, S(7))
                    local short_lbl = utf8_truncate(item.label, 8)
                    draw_text(ass, cx + cell_w / 2, ry + cell_h / 2, 5, 12, C.WHITE, short_lbl, item.active)
                    add_hitbox("popover_ep_" .. idx, cx, ry, cx + cell_w, ry + cell_h, item.action)
                end
            end
            ry = ry + row_step
        end

        -- Footer pager: ‹ 上一页   第 X / N 页 · 第 A-B 集   下一页 ›
        if has_pager then
            local fy = py + ph - S(30)
            local fh = S(24)
            local pbtn_w = S(68)
            local can_prev = state.episodePage > 1
            local can_next = state.episodePage < total_pages

            local px1 = px + pad_x
            local hov_prev = can_prev and is_hovered(px1, fy, px1 + pbtn_w, fy + fh)
            draw_rect(ass, px1, fy, pbtn_w, fh, C.PILL_BG, hov_prev and "C0" or "E6", S(6))
            draw_text(ass, px1 + pbtn_w / 2, fy + fh / 2, 5, 11, can_prev and C.WHITE or C.MUTED, "‹ 上一页", false)
            if can_prev then
                add_hitbox("ep_prev_page", px1, fy, px1 + pbtn_w, fy + fh, function()
                    state.episodePage = math.max(1, state.episodePage - 1)
                    render()
                end)
            end

            local nx1 = px + pw - pad_x - pbtn_w
            local hov_next = can_next and is_hovered(nx1, fy, nx1 + pbtn_w, fy + fh)
            draw_rect(ass, nx1, fy, pbtn_w, fh, C.PILL_BG, hov_next and "C0" or "E6", S(6))
            draw_text(ass, nx1 + pbtn_w / 2, fy + fh / 2, 5, 11, can_next and C.WHITE or C.MUTED, "下一页 ›", false)
            if can_next then
                add_hitbox("ep_next_page", nx1, fy, nx1 + pbtn_w, fy + fh, function()
                    state.episodePage = math.min(total_pages, state.episodePage + 1)
                    render()
                end)
            end

            local info = string.format("第 %d / %d 页  ·  %d-%d 集", state.episodePage, total_pages, page_start, page_end)
            draw_text(ass, px + pw / 2, fy + fh / 2, 5, 11, C.MUTED, info, false)
        end
        return
    end

    local row_step = S(36)
    local row_h = S(32)
    local max_rows = math.max(3, math.floor((dock_y - S(104)) / row_step))
    local visible_rows = math.min(#items, max_rows)
    local ph = (#items == 0) and S(92) or (visible_rows * row_step + S(46))
    local py = math.max(S(54), dock_y - ph - S(10))

    draw_card(ass, px, py, pw, ph, C.CARD_BG, "14", S(14), "D8")
    add_hitbox("popover_bg", px, py, px + pw, py + ph, function() end)

    local titles = {
        episodes  = string.format("选集 (%d)", #state.episodes),
        qualities = "画质清晰度",
        audio     = "音轨选择",
        speed     = "播放倍速",
    }
    draw_text(ass, px + S(14), py + S(21), 4, 14, C.WHITE, titles[state.drawer] or "选项", true)

    if #items == 0 then
        draw_text(ass, px + pw / 2, py + S(58), 5, 13, C.MUTED, "暂无可选项", false)
        return
    end

    local start_i = clamp(state.drawerScroll + 1, 1, math.max(1, #items - max_rows + 1))
    local end_i = math.min(#items, start_i + max_rows - 1)
    local ry = py + S(38)
    for i = start_i, end_i do
        local item = items[i]
        local hov = is_hovered(px + S(8), ry, px + pw - S(8), ry + row_h)
        local bg = item.active and C.BLUE or C.PILL_BG
        local alpha = item.active and "08" or (hov and "C8" or "E8")
        draw_rect(ass, px + S(8), ry, pw - S(16), row_h, bg, alpha, S(8))
        draw_text(ass, px + S(16), ry + row_h / 2, 4, 13, C.WHITE, utf8_truncate(item.label, 24), item.active)
        if item.active then
            draw_text(ass, px + pw - S(16), ry + row_h / 2, 6, 13, C.WHITE, "✓", true)
        end
        add_hitbox("popover_item_" .. i, px + S(8), ry, px + pw - S(8), ry + row_h, item.action)
        ry = ry + row_step
    end
end

local function render_inner()
    local osd_w, osd_h = mp.get_osd_size()
    if not osd_w or osd_w <= 0 then osd_w, osd_h = 1152, 648 end

    if IS_WIN then
        local dpi = mp.get_property_number("display-hidpi-scale", 1.0) or 1.0
        ui_scale = clamp(math.max(dpi, osd_h / 960), 1.0, 2.2)
    else
        -- macOS Retina: adapt proportionally to actual OSD dimensions against 1152x648 baseline
        -- so controls never overflow on logical-sized OSD while staying crisp on 2x physical OSD.
        ui_scale = clamp(math.min(osd_w / 1152, osd_h / 648), 0.85, 2.0)
    end

    overlay.res_x = osd_w
    overlay.res_y = osd_h
    state.hitBoxes = {}
    state.btnAnchors = {}

    local buffering = mp.get_property_bool("paused-for-cache", false)
    local is_loading = state.loading or buffering

    if not state.visible and not state.drawer and not state.telemetryOpen and not state.statusToast and not is_loading then
        overlay.data = ""
        overlay:update()
        return
    end

    local ass = assdraw.ass_new()

    -- Centered Rotating Loading / Buffering Ring + Live Speed
    if is_loading then
        local pct = mp.get_property_number("cache-buffering-state", 0) or 0
        local spd = fmt_speed(live_speed_bps())
        local msg
        if buffering and not state.resetPosPending then
            msg = string.format("正在缓冲 %d%%", math.floor(pct))
        else
            msg = state.loadingText or "正在加载播放…"
        end
        if spd ~= "" then
            msg = msg .. "  ·  " .. spd
        end
        local bw = S(math.min(380, math.max(240, #msg * 6.5 + 84)))
        local bh = S(56)
        local cx = osd_w / 2
        local cy = osd_h / 2
        draw_card(ass, cx - bw / 2, cy - bh / 2, bw, bh, C.CARD_BG, "18", S(28), "C4")
        -- 8-dot rotating spinner ring on the left side of the card
        local spin_cx = cx - bw / 2 + S(28)
        local spin_cy = cy
        local spin_r = S(10)
        local phase = (mp.get_time() or 0) * 7.0
        local dots = 8
        for i = 0, dots - 1 do
            local a = phase + (i * math.pi * 2 / dots)
            local dx = spin_cx + math.cos(a) * spin_r
            local dy = spin_cy + math.sin(a) * spin_r
            local frac = i / (dots - 1)
            local alpha_v = math.floor(0x10 + (1.0 - frac) * 0xB8)
            local dot_r = S(1.4 + frac * 1.4)
            draw_circle(ass, dx, dy, dot_r, C.SKY, string.format("%02X", clamp(alpha_v, 0, 255)))
        end
        draw_text(ass, spin_cx + S(22), cy, 4, 14, C.WHITE, msg, true)
    end

    -- Status Toast Pill
    if state.statusToast then
        local tw = S(320)
        local th = S(36)
        local ty = S(60)
        draw_card(ass, (osd_w - tw) / 2, ty, tw, th, C.CARD_BG, "1C", S(18), "C8")
        draw_text(ass, osd_w / 2, ty + th / 2, 5, 14, C.WHITE, state.statusToast, false)
    end

    if state.visible or state.drawer or state.telemetryOpen then
        -- 1. Android-style Smooth Translucent Top Scrim
        local fs = mp.get_property_bool("fullscreen", false)
        local win_max = mp.get_property_bool("window-maximized", false)
        local top_inset = (not IS_WIN and not fs) and S(32) or 0
        local top_h = S(48)
        draw_vertical_gradient(ass, 0, 0, osd_w, top_inset + S(84), C.TOP_BG, 0x6A, 0xFF, 20)

        local pill_right_edge = osd_w - S(16)
        if IS_WIN then
            add_hitbox("top_drag", 0, 0, osd_w, top_h, function()
                mp.commandv("begin-vo-dragging")
            end)

            -- Rightmost Windows Control Buttons: [—] [□/❐] [×]
            local wbtn_w = S(36)
            local wbtn_h = S(28)
            local wbtn_y = math.floor((top_h - wbtn_h) / 2)
            local wx = osd_w - S(10)

            -- Close ×
            wx = wx - wbtn_w
            local hov_close = is_hovered(wx, wbtn_y, wx + wbtn_w, wbtn_y + wbtn_h)
            if hov_close then
                draw_rect(ass, wx, wbtn_y, wbtn_w, wbtn_h, C.RED, "10", S(6))
            end
            draw_text(ass, wx + wbtn_w / 2, wbtn_y + wbtn_h / 2, 5, 15, C.WHITE, "×", true)
            add_hitbox("win_close", wx, wbtn_y, wx + wbtn_w, wbtn_y + wbtn_h, function()
                mp.commandv("quit")
            end)

            -- Maximize / Restore □
            wx = wx - wbtn_w - S(2)
            local hov_max = is_hovered(wx, wbtn_y, wx + wbtn_w, wbtn_y + wbtn_h)
            if hov_max then
                draw_rect(ass, wx, wbtn_y, wbtn_w, wbtn_h, C.PILL_HOVER, "40", S(6))
            end
            draw_text(ass, wx + wbtn_w / 2, wbtn_y + wbtn_h / 2, 5, 14, C.WHITE, (fs or win_max) and "❐" or "□", false)
            add_hitbox("win_max", wx, wbtn_y, wx + wbtn_w, wbtn_y + wbtn_h, function()
                if fs then
                    mp.set_property_bool("fullscreen", false)
                else
                    mp.commandv("cycle", "window-maximized")
                end
            end)

            -- Minimize —
            wx = wx - wbtn_w - S(2)
            local hov_min = is_hovered(wx, wbtn_y, wx + wbtn_w, wbtn_y + wbtn_h)
            if hov_min then
                draw_rect(ass, wx, wbtn_y, wbtn_w, wbtn_h, C.PILL_HOVER, "40", S(6))
            end
            draw_text(ass, wx + wbtn_w / 2, wbtn_y + wbtn_h / 2, 5, 14, C.WHITE, "—", false)
            add_hitbox("win_min", wx, wbtn_y, wx + wbtn_w, wbtn_y + wbtn_h, function()
                mp.set_property_bool("window-minimized", true)
            end)

            -- Vertical Divider
            local div_x = wx - S(10)
            draw_rect(ass, div_x, S(15), 1, S(16), C.WHITE, "C8", 0)
            pill_right_edge = div_x - S(10)
        end

        -- PC Web Telemetry Pill: ● 3840×1608  原画质 4K  |  37.9 MB/s  |  缓冲 81s
        local vw = mp.get_property_number("video-params/w", 0) or 0
        local vh = mp.get_property_number("video-params/h", 0) or 0
        local is_orig = state.isOriginal
        if is_orig == nil then
            is_orig = (state.activeQuality == "original")
        end
        local res_str = (vw > 0 and vh > 0) and string.format("%d×%d", vw, vh) or (is_orig and "原画直链" or "302 转码")
        local res_tag = (vh >= 2000 or vw >= 3800) and "4K" or ((vh >= 1000) and "1080P" or "")
        if res_tag == "" then
            local aq = string.lower(tostring(state.activeQuality or ""))
            if aq:find("4k") then res_tag = "4K"
            elseif aq:find("1080") then res_tag = "1080P" end
        end
        local quality_badge = (res_tag ~= "") and ((is_orig and "原画质 " or "302 ") .. res_tag) or (is_orig and "原画质" or "302 转码")
        local spd_str = fmt_speed(live_speed_bps())
        if spd_str == "" then spd_str = "测速中" end
        local cache_dur = math.floor(mp.get_property_number("demuxer-cache-duration", 0) or 0)
        local pill_txt = res_str .. "  " .. quality_badge .. "  |  " .. spd_str .. string.format("  |  缓冲 %ds", cache_dur)

        local pill_w = S(math.min(350, math.max(220, #pill_txt * 6.8 + 32)))
        local pill_x = pill_right_edge - pill_w
        local pill_h = S(28)
        local pill_y = top_inset + math.floor((top_h - pill_h) / 2)
        local hov_pill = is_hovered(pill_x, pill_y, pill_x + pill_w, pill_y + pill_h)
        local pill_bg = state.telemetryOpen and C.BLUE or C.CARD_BG
        local pill_alpha = state.telemetryOpen and "55" or (hov_pill and "1C" or "30")
        local pill_border = (state.telemetryOpen or hov_pill) and "60" or "D4"
        draw_card(ass, pill_x, pill_y, pill_w, pill_h, pill_bg, pill_alpha, S(14), pill_border)
        draw_circle(ass, pill_x + S(12), pill_y + pill_h / 2, S(3.5), C.EMERALD, "00")
        draw_text(ass, pill_x + S(22), pill_y + pill_h / 2, 4, 13, C.SOFT_WHITE, pill_txt, false)
        add_hitbox("telemetry_pill", pill_x, pill_y, pill_x + pill_w, pill_y + pill_h, function()
            state.telemetryOpen = not state.telemetryOpen
            if state.telemetryOpen then state.drawer = nil end
            render()
        end)

        -- Left Title (clamped before pill_x)
        local title_txt = state.title ~= "" and state.title or (mp.get_property("media-title") or "月映播放器")
        if state.episodeName ~= "" and state.episodeName ~= state.title then
            title_txt = title_txt .. " · " .. state.episodeName
        end
        local max_title_chars = math.max(12, math.floor((pill_x - S(32)) / S(15)))
        draw_text(ass, S(16), top_inset + top_h / 2, 4, 16, C.WHITE, utf8_truncate(title_txt, max_title_chars), true)

        -- Telemetry Popover Card (when telemetryOpen)
        if state.telemetryOpen then
            local tw, th = S(268), S(192)
            local tx = clamp(pill_x + pill_w - tw, S(14), osd_w - tw - S(14))
            local ty = top_inset + top_h + S(6)
            draw_card(ass, tx, ty, tw, th, C.CARD_BG, "14", S(12), "D6")
            add_hitbox("telemetry_bg", tx, ty, tx + tw, ty + th, function() end)
            draw_text(ass, tx + S(14), ty + S(20), 4, 14, C.SKY, "实时流遥测", true)
            local vcodec = string.upper(mp.get_property("video-codec", "—") or "—")
            local acodec = string.upper(mp.get_property("audio-codec-name", "—") or "—")
            local dropped = mp.get_property_number("frame-drop-count", 0) or 0
            local rows = {
                { "播放源", is_orig and "原画直连" or "云端 302 转码" },
                { "分辨率", (vw > 0) and string.format("%d × %d", vw, vh) or "—" },
                { "加载速率", spd_str },
                { "前向缓冲", string.format("%ds", cache_dur) },
                { "视频解码", utf8_truncate(vcodec, 16) },
                { "音频 / 丢帧", string.format("%s · %d", utf8_truncate(acodec, 8), dropped) },
            }
            for i, r in ipairs(rows) do
                local ry = ty + S(44) + (i - 1) * S(24)
                draw_text(ass, tx + S(14), ry, 4, 13, C.MUTED, r[1], false)
                draw_text(ass, tx + tw - S(14), ry, 6, 13, C.WHITE, r[2], false)
            end
        end

        -- 2. Android-style Smooth Bottom Scrim + Crisp White Controls (No Heavy Box Dock)
        local dock_h = S(84)
        local dock_y = osd_h - dock_h - S(4)
        local scrim_top = dock_y - S(38)
        draw_vertical_gradient(ass, 0, scrim_top, osd_w, osd_h - scrim_top, C.TOP_BG, 0xFF, 0x60, 20)

        -- 3-Layer Progress Bar (Android-style translucent white track + soft buffered + pure white played)
        local pad = S(22)
        local prog_x = pad
        local prog_w = osd_w - pad * 2
        local prog_y = dock_y + S(14)
        local dur = state.resetPosPending and 0 or (mp.get_property_number("duration", 0) or 0)
        local pos = state.resetPosPending and 0 or (mp.get_property_number("time-pos", 0) or 0)
        local ratio = (dur > 0) and clamp(pos / dur, 0, 1) or 0
        local buf_end = state.resetPosPending and 0 or (pos + (mp.get_property_number("demuxer-cache-duration", 0) or 0))
        local buf_ratio = (dur > 0) and clamp(buf_end / dur, 0, 1) or 0

        local bar_thick = is_hovered(prog_x, prog_y - S(8), prog_x + prog_w, prog_y + S(14)) and S(5.5) or S(3.5)
        local bar_top = prog_y + (S(6) - bar_thick) / 2
        draw_rect(ass, prog_x, bar_top, prog_w, bar_thick, C.WHITE, "B8", bar_thick / 2)
        if buf_ratio > ratio then
            draw_rect(ass, prog_x, bar_top, prog_w * buf_ratio, bar_thick, C.WHITE, "82", bar_thick / 2)
        end
        if ratio > 0 then
            draw_rect(ass, prog_x, bar_top, math.max(bar_thick, prog_w * ratio), bar_thick, C.WHITE, "00", bar_thick / 2)
        end
        draw_circle(ass, prog_x + prog_w * ratio, prog_y + S(3), state.draggingSeek and S(7) or S(5.5), C.WHITE, "00")

        local function seek_at_x(mx)
            if dur > 0 then
                local r = clamp((mx - prog_x) / prog_w, 0, 1)
                mp.commandv("seek", r * dur, "absolute")
            end
        end
        add_hitbox("seek", prog_x, prog_y - S(9), prog_x + prog_w, prog_y + S(15),
            function(mx) state.draggingSeek = true; seek_at_x(mx) end,
            function(mx) if state.draggingSeek then seek_at_x(mx) end end,
            function() state.draggingSeek = false end
        )

        if is_hovered(prog_x, prog_y - S(9), prog_x + prog_w, prog_y + S(15)) and dur > 0 then
            local hr = clamp((state.hoverX - prog_x) / prog_w, 0, 1)
            local tip_w = S(68)
            local tx = clamp(state.hoverX, prog_x + tip_w / 2, prog_x + prog_w - tip_w / 2)
            draw_card(ass, tx - tip_w / 2, prog_y - S(30), tip_w, S(22), C.CARD_BG, "20", S(8), "D8")
            draw_text(ass, tx, prog_y - S(19), 5, 13, C.WHITE, fmt_time(hr * dur), false)
        end

        -- Control Row (Android-style borderless pure-white text buttons)
        local btn_y = dock_y + S(36)
        local btn_h = S(30)
        local paused = mp.get_property_bool("pause", false)

        local function btn(id, x, w, label, active, fn)
            local sw = S(w)
            local hov = is_hovered(x, btn_y, x + sw, btn_y + btn_h)
            if hov then
                draw_rect(ass, x, btn_y, sw, btn_h, C.PILL_BG, "D6", S(8))
            elseif active then
                draw_rect(ass, x, btn_y, sw, btn_h, C.BLUE, "B0", S(8))
            end
            local txt_col = active and C.SKY or C.WHITE
            draw_text(ass, x + sw / 2, btn_y + btn_h / 2, 5, 14, txt_col, label, active)
            state.btnAnchors[id] = x + sw / 2
            add_hitbox("btn_" .. id, x, btn_y, x + sw, btn_y + btn_h, fn)
            return x + sw + S(6)
        end

        -- Left controls
        local lx = prog_x
        lx = btn("play", lx, 52, paused and "播放" or "暂停", false, function() mp.commandv("cycle", "pause") end)
        if #state.episodes > 1 then
            lx = btn("prev", lx, 48, "上集", false, function()
                switch_to_episode_index((state.currentIndex or 0) - 1)
            end)
            lx = btn("next", lx, 48, "下集", false, function()
                switch_to_episode_index((state.currentIndex or 0) + 1)
            end)
        end
        local time_label = state.resetPosPending and "00:00 / --:--" or (fmt_time(pos) .. " / " .. fmt_time(dur))
        draw_text(ass, lx + S(4), btn_y + btn_h / 2, 4, 13, C.SOFT_WHITE, time_label, false)

        -- Right controls (rendered right-to-left; 选集 is pinned at highest priority so it is never dropped)
        local cur_sid = mp.get_property_number("sid", -1)
        local sub_active = (cur_sid and cur_sid > 0) or (state.drawer == "sub")
        local sp = mp.get_property_number("speed", 1.0) or 1.0
        local q_label = "画质"
        for _, q in ipairs(state.qualities) do
            if q.id == state.activeQuality and q.label then
                q_label = utf8_truncate(q.label, 6)
                break
            end
        end

        local right_btns = {
            { id = "fs", w = 48, label = fs and "窗口" or "全屏", active = fs, fn = function() mp.commandv("cycle", "fullscreen") end },
        }
        if #state.episodes > 1 then
            table.insert(right_btns, { id = "episodes", w = 68, label = string.format("选集(%d)", #state.episodes), active = (state.drawer == "episodes"), fn = function() toggle_drawer("episodes") end })
        end
        table.insert(right_btns, { id = "sub", w = 48, label = "字幕", active = sub_active, fn = function() toggle_drawer("sub") end })
        table.insert(right_btns, { id = "audio", w = 48, label = "音轨", active = (state.drawer == "audio"), fn = function() toggle_drawer("audio") end })
        table.insert(right_btns, { id = "qualities", w = 62, label = q_label, active = (state.drawer == "qualities"), fn = function() toggle_drawer("qualities") end })
        table.insert(right_btns, { id = "speed", w = 48, label = string.format("%.2gx", sp), active = (state.drawer == "speed"), fn = function() toggle_drawer("speed") end })
        local aspect_lbl = (ASPECT_MODES[state.aspectMode] and ASPECT_MODES[state.aspectMode].label) or "原始"
        table.insert(right_btns, { id = "aspect", w = 48, label = aspect_lbl, active = (state.aspectMode ~= 1), fn = cycle_aspect_mode })

        local rx = prog_x + prog_w
        for _, b in ipairs(right_btns) do
            local bw = S(b.w)
            rx = rx - bw
            if rx > lx + S(120) then
                btn(b.id, rx, b.w, b.label, b.active, b.fn)
            end
            rx = rx - S(6)
        end

        -- Volume Slider + Mute Icon (immediately left of Quality button, matching PC Web)
        local vol_slider_w = S(68)
        local vol_icon_w = 38
        if rx - (vol_slider_w + S(vol_icon_w) + S(14)) > lx + S(95) then
            local vx = rx - vol_slider_w
            local vol = mp.get_property_number("volume", 100) or 100
            local mute = mp.get_property_bool("mute", false)
            local eff_vol = mute and 0 or clamp(vol, 0, 100)
            local vr = eff_vol / 100.0
            local vy = btn_y + btn_h / 2 - S(2)

            draw_rect(ass, vx, vy, vol_slider_w, S(4), C.WHITE, "BF", S(2))
            if vr > 0 then
                draw_rect(ass, vx, vy, math.max(S(4), vol_slider_w * vr), S(4), C.BLUE, "00", S(2))
            end
            draw_circle(ass, vx + vol_slider_w * vr, vy + S(2), state.draggingVol and S(6) or S(5), C.WHITE, "00")

            local function set_vol_at_x(mx)
                local r = clamp((mx - vx) / vol_slider_w, 0, 1)
                local nv = math.floor(r * 100 + 0.5)
                mp.set_property_bool("mute", nv == 0)
                mp.set_property_number("volume", nv)
                render()
            end
            add_hitbox("vol_slider", vx - S(4), btn_y, vx + vol_slider_w + S(4), btn_y + btn_h,
                function(mx) state.draggingVol = true; set_vol_at_x(mx) end,
                function(mx) if state.draggingVol then set_vol_at_x(mx) end end,
                function() state.draggingVol = false; show_toast(string.format("音量 %d%%", math.floor(mp.get_property_number("volume", 100) or 0))) end
            )

            local mix = vx - S(vol_icon_w) - S(6)
            btn("mute", mix, vol_icon_w, (mute or eff_vol == 0) and "静音" or "音量", mute, function()
                mp.commandv("cycle", "mute")
            end)
        end

        -- 3. Anchored Popover above clicked button
        if state.drawer == "sub" then
            render_sub_popover(ass, dock_y, osd_w)
        elseif state.drawer then
            render_simple_popover(ass, dock_y, osd_w)
        end
    end

    overlay.data = ass.text
    overlay:update()
end

function render()
    local ok, err = pcall(render_inner)
    if not ok then
        msg.error("mooncast_osc render error: " .. tostring(err))
    end
end

local function reset_hide_timer()
    state.visible = true
    if state.hideTimer then state.hideTimer:kill() end
    state.hideTimer = mp.add_timeout(3.0, function()
        if not state.drawer and not state.telemetryOpen and not state.draggingSeek and not state.draggingVol then
            state.visible = false
            render()
        end
    end)
    render()
end

mp.register_script_message("mc-sync", function(payload)
    local ok, data = pcall(utils.parse_json, payload)
    if not ok or type(data) ~= "table" then return end
    if data.title then state.title = data.title end
    if data.episodeName then state.episodeName = data.episodeName end
    if data.currentIndex ~= nil then state.currentIndex = data.currentIndex end
    if data.activeQuality then
        state.activeQuality = data.activeQuality
        if data.isOriginal == nil then
            state.isOriginal = (data.activeQuality == "original")
        end
    end
    if data.isOriginal ~= nil then state.isOriginal = data.isOriginal and true or false end
    if data.proxySpeedBps ~= nil then state.proxySpeedBps = data.proxySpeedBps end
    if type(data.episodes) == "table" then state.episodes = data.episodes end
    if type(data.qualities) == "table" then state.qualities = data.qualities end
    if type(data.onlineSubs) == "table" then state.onlineSubs = data.onlineSubs end
    if type(data.cachedSubs) == "table" then state.cachedSubs = data.cachedSubs end
    if data.onlineSearchDone ~= nil then state.onlineSearchDone = data.onlineSearchDone end
    if data.onlineSearchError ~= nil then state.onlineSearchError = data.onlineSearchError end
    if data.loading ~= nil then
        state.loading = data.loading and true or false
        if not state.loading and state.spinnerTimer then
            state.spinnerTimer:stop()
        end
    end
    if data.resetPosPending ~= nil then state.resetPosPending = data.resetPosPending and true or false end
    if data.toast and data.toast ~= "" then show_toast(data.toast) end
    render()
end)

mp.add_forced_key_binding("MOUSE_MOVE", "mc-mouse-move", function()
    local mx, my = mp.get_mouse_pos()
    state.hoverX, state.hoverY = mx or -1, my or -1
    if state.draggingSeek or state.draggingVol then
        for i = #state.hitBoxes, 1, -1 do
            local hb = state.hitBoxes[i]
            if (state.draggingSeek and hb.id == "seek") or (state.draggingVol and hb.id == "vol_slider") then
                if hb.on_move then hb.on_move(state.hoverX, state.hoverY) end
                break
            end
        end
    end
    reset_hide_timer()
end)

mp.add_forced_key_binding("MBTN_LEFT", "mc-mouse-click", function(tbl)
    local ev = tbl and tbl.event or "down"
    local mx, my = mp.get_mouse_pos()
    if ev == "up" then
        if state.draggingSeek or state.draggingVol then
            for i = #state.hitBoxes, 1, -1 do
                local hb = state.hitBoxes[i]
                if (state.draggingSeek and hb.id == "seek") or (state.draggingVol and hb.id == "vol_slider") then
                    if hb.on_up then hb.on_up(mx or 0, my or 0) end
                    break
                end
            end
            state.draggingSeek = false
            state.draggingVol = false
            reset_hide_timer()
        end
        return
    end

    if not mx or not my then return end
    for i = #state.hitBoxes, 1, -1 do
        local hb = state.hitBoxes[i]
        if mx >= hb.x1 and mx <= hb.x2 and my >= hb.y1 and my <= hb.y2 then
            if hb.on_down then hb.on_down(mx, my) end
            reset_hide_timer()
            return
        end
    end
    if state.drawer or state.telemetryOpen then
        state.drawer = nil
        state.telemetryOpen = false
        render()
        return
    end
    mp.commandv("cycle", "pause")
    reset_hide_timer()
end, { complex = true })

mp.add_forced_key_binding("MBTN_LEFT_DBL", "mc-mouse-dbl", function()
    local mx, my = mp.get_mouse_pos()
    local _, osd_h = mp.get_osd_size()
    if not my or not osd_h then return end
    if IS_WIN then
        if my <= 44 then
            mp.commandv("cycle", "window-maximized")
        elseif my < osd_h - 90 then
            mp.commandv("cycle", "fullscreen")
        end
    else
        local fs = mp.get_property_bool("fullscreen", false)
        if not fs and my <= S(32) then return end
        if my < osd_h - S(90) then
            mp.commandv("cycle", "fullscreen")
        end
    end
end)

mp.add_forced_key_binding("WHEEL_UP", "mc-wheel-up", function()
    if state.drawer == "episodes" and #state.episodes > 6 then
        state.episodePage = math.max(1, (state.episodePage or 1) - 1)
        render()
    elseif state.drawer then
        state.drawerScroll = math.max(0, state.drawerScroll - 1)
        render()
    else
        mp.commandv("add", "volume", "5")
        local v = math.floor(clamp((mp.get_property_number("volume", 100) or 100), 0, 130))
        show_toast(string.format("音量 %d%%", v))
    end
end)

mp.add_forced_key_binding("WHEEL_DOWN", "mc-wheel-down", function()
    if state.drawer == "episodes" and #state.episodes > 6 then
        local total_pages = math.max(1, math.ceil(#state.episodes / math.max(1, state.episodePageSize or 40)))
        state.episodePage = math.min(total_pages, (state.episodePage or 1) + 1)
        render()
    elseif state.drawer then
        state.drawerScroll = state.drawerScroll + 1
        render()
    else
        mp.commandv("add", "volume", "-5")
        local v = math.floor(clamp((mp.get_property_number("volume", 100) or 100), 0, 130))
        show_toast(string.format("音量 %d%%", v))
    end
end)

mp.add_forced_key_binding("ESC", "mc-esc", function()
    if state.drawer or state.telemetryOpen then
        state.drawer = nil
        state.telemetryOpen = false
        render()
    elseif mp.get_property_bool("fullscreen", false) then
        mp.set_property_bool("fullscreen", false)
    end
end)

state.spinnerTimer = mp.add_periodic_timer(0.05, function()
    if state.loading or mp.get_property_bool("paused-for-cache", false) then
        render()
    else
        state.spinnerTimer:stop()
    end
end)

mp.register_event("start-file", function()
    state.loading = true
    if not state.resetPosPending then
        state.loadingText = "正在加载播放…"
    end
    if state.spinnerTimer then state.spinnerTimer:resume() end
    render()
end)

mp.register_event("playback-restart", function()
    state.loading = false
    state.resetPosPending = false
    if not mp.get_property_bool("paused-for-cache", false) and state.spinnerTimer then
        state.spinnerTimer:stop()
    end
    render()
end)

mp.observe_property("time-pos", "number", function(_, val)
    if val and val > 0.05 and state.loading and not state.resetPosPending and not mp.get_property_bool("paused-for-cache", false) then
        state.loading = false
        if state.spinnerTimer then state.spinnerTimer:stop() end
        render()
    elseif state.visible then
        render()
    end
end)
mp.observe_property("pause", "bool", function() render() end)
mp.observe_property("fullscreen", "bool", function() render() end)
mp.observe_property("window-maximized", "bool", function() render() end)
mp.observe_property("paused-for-cache", "bool", function(_, val)
    if val then
        if state.spinnerTimer then state.spinnerTimer:resume() end
    elseif not state.loading and state.spinnerTimer then
        state.spinnerTimer:stop()
    end
    render()
end)
mp.observe_property("cache-buffering-state", "number", function()
    if mp.get_property_bool("paused-for-cache", false) then render() end
end)

apply_aspect_mode(state.aspectMode, false)
reset_hide_timer()
