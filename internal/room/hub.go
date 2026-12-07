package room

import (
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"sync"
	"time"

	"mooncast/internal/database"
)

type Hub struct {
	log          *slog.Logger
	maxMembers   int
	emptyTTL     time.Duration
	idleTTL      time.Duration
	pingInterval time.Duration
	pongTimeout  time.Duration

	mu        sync.RWMutex
	rooms     map[string]*Room
	hostRooms map[int64]string
}

func NewHub(log *slog.Logger) *Hub {
	return &Hub{
		log:          log,
		maxMembers:   MaxRoomMembers,
		emptyTTL:     EmptyRoomTTL,
		idleTTL:      IdleRoomTTL,
		pingInterval: PingInterval,
		pongTimeout:  PongTimeout,
		rooms:        make(map[string]*Room),
		hostRooms:    make(map[int64]string),
	}
}

func newRoomID() string {
	b := make([]byte, 5)
	_, _ = rand.Read(b)
	return "rm_" + hex.EncodeToString(b)
}

func (h *Hub) CreateRoom(host RoomMember, media database.MediaItem, episodes []database.MediaEpisode, initEpisodeID int64, initPosSec float64) (*Room, error) {
	if len(episodes) == 0 {
		return nil, ErrRoomNotFound
	}
	initEp := episodes[0]
	if initEpisodeID > 0 {
		for _, e := range episodes {
			if e.ID == initEpisodeID {
				initEp = e
				break
			}
		}
	}

	h.mu.Lock()
	var oldRoom *Room
	if oldID, ok := h.hostRooms[host.UserID]; ok {
		if r, exists := h.rooms[oldID]; exists {
			oldRoom = r
			delete(h.rooms, oldID)
		}
		delete(h.hostRooms, host.UserID)
	}
	id := newRoomID()
	if initPosSec < 0 {
		initPosSec = 0
	}
	r := newRoom(h, id, host, media, episodes, initEp, initPosSec, h.log)
	h.rooms[id] = r
	h.hostRooms[host.UserID] = id
	h.mu.Unlock()

	if oldRoom != nil {
		oldRoom.closeAll("host_created_new")
	}
	if h.log != nil {
		h.log.Info("创建共享观影房间", "room_id", id, "host_user_id", host.UserID, "media_title", media.Title)
	}
	return r, nil
}

func (h *Hub) GetRoom(id string) (*Room, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	r, ok := h.rooms[id]
	return r, ok
}

// GetUserRoom 返回当前用户作为房主创建的活跃房间（若无，则返回其正参与的活跃房间）。
func (h *Hub) GetUserRoom(userID int64) (*Room, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if rid, ok := h.hostRooms[userID]; ok {
		if r, exists := h.rooms[rid]; exists {
			return r, true
		}
	}
	for _, r := range h.rooms {
		r.mu.RLock()
		_, in := r.clients[userID]
		r.mu.RUnlock()
		if in {
			return r, true
		}
	}
	return nil, false
}

func (h *Hub) ActiveRoomCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.rooms)
}

func (h *Hub) DissolveRoom(id string, requesterUserID int64) error {
	h.mu.Lock()
	r, ok := h.rooms[id]
	if !ok {
		h.mu.Unlock()
		return ErrRoomNotFound
	}
	if r.hostID != requesterUserID {
		h.mu.Unlock()
		return ErrForbidden
	}
	delete(h.rooms, id)
	if h.hostRooms[r.hostID] == id {
		delete(h.hostRooms, r.hostID)
	}
	h.mu.Unlock()

	r.closeAll("host_dissolved")
	if h.log != nil {
		h.log.Info("房主解散共享观影房间", "room_id", id, "host_user_id", requesterUserID)
	}
	return nil
}

func (h *Hub) DestroyRoom(id, reason string) {
	h.mu.Lock()
	r, ok := h.rooms[id]
	if !ok {
		h.mu.Unlock()
		return
	}
	delete(h.rooms, id)
	if h.hostRooms[r.hostID] == id {
		delete(h.hostRooms, r.hostID)
	}
	h.mu.Unlock()

	r.closeAll(reason)
	if h.log != nil {
		h.log.Info("共享观影房间已回收销毁", "room_id", id, "reason", reason)
	}
}

func (h *Hub) DestroyRoomIfEmpty(id string) {
	h.mu.Lock()
	r, ok := h.rooms[id]
	if !ok {
		h.mu.Unlock()
		return
	}
	if !r.isEmpty() {
		h.mu.Unlock()
		return
	}
	delete(h.rooms, id)
	if h.hostRooms[r.hostID] == id {
		delete(h.hostRooms, r.hostID)
	}
	h.mu.Unlock()

	r.closeAll("empty_timeout")
	if h.log != nil {
		h.log.Info("无人共享观影房间已自动销毁回收", "room_id", id)
	}
}

func (h *Hub) CloseAll() {
	h.mu.Lock()
	all := make([]*Room, 0, len(h.rooms))
	for _, r := range h.rooms {
		all = append(all, r)
	}
	h.rooms = make(map[string]*Room)
	h.hostRooms = make(map[int64]string)
	h.mu.Unlock()
	for _, r := range all {
		r.closeAll("server_shutdown")
	}
}
