package room

import (
	"context"
	"encoding/json"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"mooncast/internal/database"
)

type clientConn struct {
	room        *Room
	conn        *websocket.Conn
	userID      int64
	username    string
	displayName string
	role        string
	send        chan []byte
	closeOnce   sync.Once
}

func (c *clientConn) closeConn() {
	c.closeOnce.Do(func() {
		close(c.send)
		if c.conn != nil {
			_ = c.conn.Close()
		}
	})
}

type Room struct {
	hub      *Hub
	id       string
	hostID   int64
	media    database.MediaItem
	episodes []database.MediaEpisode
	epByID   map[int64]database.MediaEpisode
	log      *slog.Logger

	ctx    context.Context
	cancel context.CancelFunc

	mu         sync.RWMutex
	closed     bool
	state      RoomState
	clients    map[int64]*clientConn
	emptyTimer *time.Timer
	idleTimer  *time.Timer
}

func newRoom(hub *Hub, id string, host RoomMember, media database.MediaItem, episodes []database.MediaEpisode, initEp database.MediaEpisode, initPosSec float64, log *slog.Logger) *Room {
	ctx, cancel := context.WithCancel(context.Background())
	epMap := make(map[int64]database.MediaEpisode, len(episodes))
	for _, e := range episodes {
		epMap[e.ID] = e
	}
	epName := strings.TrimSpace(initEp.Title)
	if epName == "" {
		epName = strings.TrimSpace(initEp.FileName)
	}
	nowMs := time.Now().UnixMilli()
	r := &Room{
		hub:      hub,
		id:       id,
		hostID:   host.UserID,
		media:    media,
		episodes: episodes,
		epByID:   epMap,
		log:      log,
		ctx:      ctx,
		cancel:   cancel,
		clients:  make(map[int64]*clientConn),
		state: RoomState{
			RoomID:              id,
			HostUserID:          host.UserID,
			AllowMemberControl:  true,
			MaxMembers:          hub.maxMembers,
			MediaItemID:         media.ID,
			EpisodeID:           initEp.ID,
			FID:                 initEp.QuarkFID,
			EpisodeName:         epName,
			Playing:             false,
			PositionSec:         initPosSec,
			PlaybackRate:        1.0,
			PreferredResolution: "",
			SubtitleKey:         "",
			UpdatedAtMs:         nowMs,
			UpdatedByUserID:     host.UserID,
			Version:             1,
		},
	}
	// 刚创建时启动空房倒计时与最长闲置兜底，防止创建后从未连入 WS 导致残留
	r.emptyTimer = time.AfterFunc(hub.emptyTTL, func() {
		hub.DestroyRoomIfEmpty(id)
	})
	r.idleTimer = time.AfterFunc(hub.idleTTL, func() {
		hub.DestroyRoom(id, "idle_timeout")
	})
	return r
}

func (r *Room) ID() string     { return r.id }
func (r *Room) HostID() int64  { return r.hostID }
func (r *Room) Media() database.MediaItem { return r.media }

func (r *Room) EpisodeByID(epID int64) (database.MediaEpisode, bool) {
	if epID <= 0 {
		r.mu.RLock()
		epID = r.state.EpisodeID
		r.mu.RUnlock()
	}
	ep, ok := r.epByID[epID]
	return ep, ok
}

func (r *Room) CanAccess(userID int64) (bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed {
		return false, ErrRoomNotFound
	}
	if userID == r.hostID {
		return true, nil
	}
	if _, exists := r.clients[userID]; exists {
		return true, nil
	}
	if len(r.clients) >= r.hub.maxMembers {
		return false, ErrRoomFull
	}
	return true, nil
}

func (r *Room) Snapshot(userID int64) RoomSnapshot {
	r.mu.RLock()
	defer r.mu.RUnlock()
	members := r.membersLocked()
	role := "member"
	if userID == r.hostID {
		role = "host"
	}
	_, alreadyIn := r.clients[userID]
	isFull := !alreadyIn && userID != r.hostID && len(r.clients) >= r.hub.maxMembers
	return RoomSnapshot{
		RoomID:      r.id,
		SharePath:   "/#/room/" + r.id,
		Role:        role,
		State:       r.state,
		Media:       r.media,
		Episodes:    r.episodes,
		Members:     members,
		MemberCount: len(members),
		MaxMembers:  r.hub.maxMembers,
		IsFull:      isFull,
	}
}

func (r *Room) membersLocked() []RoomMember {
	out := make([]RoomMember, 0, len(r.clients))
	for _, c := range r.clients {
		out = append(out, RoomMember{
			UserID:      c.userID,
			Username:    c.username,
			DisplayName: c.displayName,
			Role:        c.role,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Role != out[j].Role {
			return out[i].Role == "host"
		}
		return out[i].UserID < out[j].UserID
	})
	return out
}

func (r *Room) JoinWS(conn *websocket.Conn, user RoomMember) error {
	role := "member"
	if user.UserID == r.hostID {
		role = "host"
	}
	c := &clientConn{
		room:        r,
		conn:        conn,
		userID:      user.UserID,
		username:    user.Username,
		displayName: user.DisplayName,
		role:        role,
		send:        make(chan []byte, SendBufSize),
	}
	if c.displayName == "" {
		c.displayName = c.username
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return ErrRoomNotFound
	}
	old, exists := r.clients[c.userID]
	if !exists && len(r.clients) >= r.hub.maxMembers {
		r.mu.Unlock()
		return ErrRoomFull
	}
	// 取消空房销毁定时器
	if r.emptyTimer != nil {
		r.emptyTimer.Stop()
		r.emptyTimer = nil
	}
	r.clients[c.userID] = c
	welcome := OutgoingMsg{
		Type:         "welcome",
		ServerTimeMs: time.Now().UnixMilli(),
		Role:         c.role,
		State:        ptrState(r.state),
		Members:      r.membersLocked(),
		Count:        len(r.clients),
		MaxMembers:   r.hub.maxMembers,
	}
	membersMsg := OutgoingMsg{
		Type:       "members_update",
		Members:    welcome.Members,
		Count:      len(r.clients),
		MaxMembers: r.hub.maxMembers,
	}
	others := make([]*clientConn, 0, len(r.clients))
	for uid, cli := range r.clients {
		if uid != c.userID {
			others = append(others, cli)
		}
	}
	r.mu.Unlock()

	// 若同用户多开/重连，顶掉旧连接
	if old != nil {
		old.closeConn()
	}

	go c.writePump()
	c.enqueue(welcome)
	broadcastTo(others, membersMsg)

	// 阻塞读直到断开
	c.readPump()
	return nil
}

func (r *Room) unregister(c *clientConn) {
	r.mu.Lock()
	if cur, ok := r.clients[c.userID]; !ok || cur != c {
		r.mu.Unlock()
		c.closeConn()
		return
	}
	delete(r.clients, c.userID)
	remaining := len(r.clients)
	if !r.closed && remaining == 0 {
		if r.emptyTimer != nil {
			r.emptyTimer.Stop()
		}
		id := r.id
		r.emptyTimer = time.AfterFunc(r.hub.emptyTTL, func() {
			r.hub.DestroyRoomIfEmpty(id)
		})
	}
	membersMsg := OutgoingMsg{
		Type:       "members_update",
		Members:    r.membersLocked(),
		Count:      remaining,
		MaxMembers: r.hub.maxMembers,
	}
	targets := r.allClientsLocked()
	r.mu.Unlock()

	c.closeConn()
	if remaining > 0 {
		broadcastTo(targets, membersMsg)
	}
}

func (r *Room) handleMessage(c *clientConn, raw []byte) {
	var msg IncomingMsg
	if err := json.Unmarshal(raw, &msg); err != nil {
		return
	}
	switch msg.Type {
	case "sync_ping":
		c.enqueue(OutgoingMsg{
			Type:         "sync_pong",
			ClientTsMs:   msg.ClientTsMs,
			ServerTimeMs: time.Now().UnixMilli(),
		})
		return
	case "host_set_permission":
		if c.role != "host" {
			c.enqueue(OutgoingMsg{Type: "error", Code: "forbidden", Message: "仅房主可修改控制权限"})
			return
		}
		if msg.AllowMemberControl == nil {
			return
		}
		allow := *msg.AllowMemberControl
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			return
		}
		r.state.AllowMemberControl = allow
		r.state.Version++
		r.resetIdleLocked()
		targets := r.allClientsLocked()
		r.mu.Unlock()
		broadcastTo(targets, OutgoingMsg{
			Type:               "permission_update",
			AllowMemberControl: &allow,
			Operator:           c.displayName,
		})

	case "ctrl_state":
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			return
		}
		if c.role != "host" && !r.state.AllowMemberControl {
			r.mu.Unlock()
			c.enqueue(OutgoingMsg{
				Type:    "error",
				Code:    "member_control_disabled",
				Message: "房主已禁用成员控制进度权限",
			})
			return
		}
		// 校验切集是否合法
		if msg.EpisodeID != nil && *msg.EpisodeID != r.state.EpisodeID {
			ep, ok := r.epByID[*msg.EpisodeID]
			if !ok {
				r.mu.Unlock()
				c.enqueue(OutgoingMsg{Type: "error", Code: "invalid_episode", Message: "无效的剧集 ID"})
				return
			}
			r.state.EpisodeID = ep.ID
			r.state.FID = ep.QuarkFID
			epName := strings.TrimSpace(ep.Title)
			if epName == "" {
				epName = strings.TrimSpace(ep.FileName)
			}
			r.state.EpisodeName = epName
			r.state.PositionSec = 0
		}
		if msg.Playing != nil {
			r.state.Playing = *msg.Playing
		}
		if msg.PositionSec != nil && *msg.PositionSec >= 0 {
			r.state.PositionSec = *msg.PositionSec
		}
		if msg.PlaybackRate != nil && *msg.PlaybackRate >= 0.25 && *msg.PlaybackRate <= 4.0 {
			r.state.PlaybackRate = *msg.PlaybackRate
		}
		if msg.PreferredResolution != nil {
			r.state.PreferredResolution = strings.TrimSpace(*msg.PreferredResolution)
		}
		if msg.SubtitleKey != nil {
			r.state.SubtitleKey = strings.TrimSpace(*msg.SubtitleKey)
		}
		nowMs := time.Now().UnixMilli()
		r.state.UpdatedAtMs = nowMs
		r.state.UpdatedByUserID = c.userID
		r.state.Version++
		r.resetIdleLocked()
		st := r.state
		targets := r.allClientsLocked()
		r.mu.Unlock()

		broadcastTo(targets, OutgoingMsg{
			Type:         "state_sync",
			ServerTimeMs: nowMs,
			State:        &st,
			Operator:     c.displayName,
			Action:       msg.Action,
		})
	}
}

func (r *Room) resetIdleLocked() {
	if r.idleTimer != nil {
		r.idleTimer.Reset(r.hub.idleTTL)
	}
}

func (r *Room) allClientsLocked() []*clientConn {
	out := make([]*clientConn, 0, len(r.clients))
	for _, c := range r.clients {
		out = append(out, c)
	}
	return out
}

func (r *Room) isEmpty() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.clients) == 0
}

func (r *Room) closeAll(reason string) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	if r.emptyTimer != nil {
		r.emptyTimer.Stop()
		r.emptyTimer = nil
	}
	if r.idleTimer != nil {
		r.idleTimer.Stop()
		r.idleTimer = nil
	}
	targets := r.allClientsLocked()
	r.clients = make(map[int64]*clientConn)
	r.mu.Unlock()

	notice := OutgoingMsg{Type: "room_dissolved", Reason: reason}
	broadcastTo(targets, notice)
	// 给写协程极短时间刷出 room_dissolved 再彻底关闭连接
	time.AfterFunc(120*time.Millisecond, func() {
		for _, c := range targets {
			c.closeConn()
		}
		r.cancel()
	})
}

func (c *clientConn) enqueue(msg OutgoingMsg) {
	raw, err := json.Marshal(msg)
	if err != nil {
		return
	}
	defer func() { _ = recover() }()
	select {
	case c.send <- raw:
	default:
		go c.room.unregister(c)
	}
}

func broadcastTo(targets []*clientConn, msg OutgoingMsg) {
	if len(targets) == 0 {
		return
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		return
	}
	for _, c := range targets {
		func(cli *clientConn) {
			defer func() { _ = recover() }()
			select {
			case cli.send <- raw:
			default:
				go cli.room.unregister(cli)
			}
		}(c)
	}
}

func (c *clientConn) readPump() {
	defer c.room.unregister(c)
	c.conn.SetReadLimit(MaxReadBytes)
	_ = c.conn.SetReadDeadline(time.Now().Add(c.room.hub.pongTimeout))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(c.room.hub.pongTimeout))
	})
	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		c.room.handleMessage(c, data)
	}
}

func (c *clientConn) writePump() {
	ticker := time.NewTicker(c.room.hub.pingInterval)
	defer func() {
		ticker.Stop()
		c.closeConn()
	}()
	for {
		select {
		case data, ok := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(WriteTimeout))
			if !ok {
				_ = c.conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}
			if err := c.conn.WriteMessage(websocket.TextMessage, data); err != nil {
				return
			}
		case <-ticker.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(WriteTimeout))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		case <-c.room.ctx.Done():
			return
		}
	}
}

func ptrState(s RoomState) *RoomState {
	cp := s
	return &cp
}
