package room

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"mooncast/internal/database"
)

func testWSServer(t *testing.T, r *Room, user RoomMember) (*httptest.Server, *websocket.Conn) {
	t.Helper()
	up := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		conn, err := up.Upgrade(w, req, nil)
		if err != nil {
			return
		}
		_ = r.JoinWS(conn, user)
	}))
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		srv.Close()
		t.Fatalf("dial ws: %v", err)
	}
	return srv, conn
}

func readMsg(t *testing.T, conn *websocket.Conn) OutgoingMsg {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, data, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read ws: %v", err)
	}
	var m OutgoingMsg
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal ws: %v", err)
	}
	return m
}

func TestRoomEmptyAutoDestroyAndZeroLeak(t *testing.T) {
	hub := NewHub(nil)
	hub.emptyTTL = 120 * time.Millisecond
	hub.pingInterval = 500 * time.Millisecond
	baseG := runtime.NumGoroutine()

	r, err := hub.CreateRoom(
		RoomMember{UserID: 1, Username: "host", DisplayName: "房主"},
		database.MediaItem{ID: 10, UserID: 1, Title: "测试剧集"},
		[]database.MediaEpisode{{ID: 101, MediaItemID: 10, QuarkFID: "fid1", Title: "第1集"}},
		101,
		0,
	)
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	srv, conn := testWSServer(t, r, RoomMember{UserID: 1, Username: "host", DisplayName: "房主"})
	defer srv.Close()

	welcome := readMsg(t, conn)
	if welcome.Type != "welcome" || welcome.Role != "host" {
		t.Fatalf("unexpected welcome: %+v", welcome)
	}

	// 主动断开，等待空房 120ms 自动销毁
	_ = conn.Close()
	time.Sleep(350 * time.Millisecond)

	if hub.ActiveRoomCount() != 0 {
		t.Fatalf("expected 0 active rooms after emptyTTL, got %d", hub.ActiveRoomCount())
	}
	srv.Close()
	time.Sleep(150 * time.Millisecond)
	afterG := runtime.NumGoroutine()
	if afterG > baseG+2 {
		t.Fatalf("goroutine leak detected: before=%d after=%d", baseG, afterG)
	}
}

func TestRoomFiveMemberCapAndHostLock(t *testing.T) {
	hub := NewHub(nil)
	hub.emptyTTL = 5 * time.Second
	r, err := hub.CreateRoom(
		RoomMember{UserID: 1, Username: "u1", DisplayName: "房主"},
		database.MediaItem{ID: 10, UserID: 1, Title: "测试剧集"},
		[]database.MediaEpisode{
			{ID: 101, MediaItemID: 10, QuarkFID: "fid1", Title: "第1集"},
			{ID: 102, MediaItemID: 10, QuarkFID: "fid2", Title: "第2集"},
		},
		101,
		0,
	)
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	// 加入 5 个不同用户（含房主）
	var srvs []*httptest.Server
	var conns []*websocket.Conn
	for uid := int64(1); uid <= 5; uid++ {
		s, c := testWSServer(t, r, RoomMember{UserID: uid, Username: "u", DisplayName: "成员"})
		srvs = append(srvs, s)
		conns = append(conns, c)
		_ = readMsg(t, c) // welcome
	}
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
		for _, s := range srvs {
			s.Close()
		}
		hub.CloseAll()
	}()

	// 第 6 人被拒绝
	if ok, err := r.CanAccess(6); ok || err != ErrRoomFull {
		t.Fatalf("expected ErrRoomFull for 6th user, got ok=%v err=%v", ok, err)
	}
	// 已在房间的成员（uid=2）允许重连
	if ok, err := r.CanAccess(2); !ok || err != nil {
		t.Fatalf("expected existing member allowed, got ok=%v err=%v", ok, err)
	}
	// 非房主解散必须返回 ErrForbidden
	if err := hub.DissolveRoom(r.ID(), 2); err != ErrForbidden {
		t.Fatalf("expected ErrForbidden for member dissolve, got %v", err)
	}

	// 房主关闭成员控制权限
	allow := false
	_ = conns[0].WriteJSON(IncomingMsg{Type: "host_set_permission", AllowMemberControl: &allow})
	time.Sleep(80 * time.Millisecond)

	// 成员尝试拖动进度应被拒绝
	pos := 120.0
	_ = conns[1].WriteJSON(IncomingMsg{Type: "ctrl_state", Action: "seek", PositionSec: &pos})
	gotDenied := false
	for i := 0; i < 8; i++ {
		m := readMsg(t, conns[1])
		if m.Type == "error" && m.Code == "member_control_disabled" {
			gotDenied = true
			break
		}
	}
	if !gotDenied {
		t.Fatalf("expected member_control_disabled error for locked room")
	}

	// 房主解散房间
	if err := hub.DissolveRoom(r.ID(), 1); err != nil {
		t.Fatalf("host dissolve: %v", err)
	}
	if hub.ActiveRoomCount() != 0 {
		t.Fatalf("expected 0 rooms after dissolve")
	}
}
