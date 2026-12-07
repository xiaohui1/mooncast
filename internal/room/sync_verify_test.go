package room

import (
	"math"
	"testing"
	"time"

	"mooncast/internal/database"
)

// computeExpectedPos 与前端 useRoomSync.ts 完全一致的时间轴推算公式
func computeExpectedPos(st RoomState, clientNowMs, clockOffsetMs int64) float64 {
	if !st.Playing {
		return st.PositionSec
	}
	elapsedSec := float64(clientNowMs+clockOffsetMs-st.UpdatedAtMs) / 1000.0
	if elapsedSec < 0 {
		elapsedSec = 0
	}
	rate := st.PlaybackRate
	if rate <= 0 {
		rate = 1.0
	}
	return st.PositionSec + elapsedSec*rate
}

func TestRoomTimelineSyncAccuracyAndNoPingPong(t *testing.T) {
	hub := NewHub(nil)
	hub.emptyTTL = 5 * time.Second
	defer hub.CloseAll()

	r, err := hub.CreateRoom(
		RoomMember{UserID: 1, Username: "hui", DisplayName: "管理员"},
		database.MediaItem{ID: 10, UserID: 1, Title: "两京十五日"},
		[]database.MediaEpisode{{ID: 101, MediaItemID: 10, QuarkFID: "fid1", Title: "第6集"}},
		101,
		960.0,
	)
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	srvA, connA := testWSServer(t, r, RoomMember{UserID: 1, Username: "hui", DisplayName: "管理员"})
	defer srvA.Close()
	defer connA.Close()
	wA := readMsg(t, connA)
	if wA.Type != "welcome" || wA.State.PositionSec != 960.0 {
		t.Fatalf("expected initial resume pos 960.0, got %+v", wA.State)
	}

	srvB, connB := testWSServer(t, r, RoomMember{UserID: 4, Username: "bbz", DisplayName: "八宝粥"})
	defer srvB.Close()
	defer connB.Close()
	_ = readMsg(t, connB) // welcome
	_ = readMsg(t, connA) // members_update

	// 模拟客户端 B 本地时钟比服务器慢 450ms，通过 sync_ping/sync_pong 校准偏移
	simulatedSkewMs := int64(-450)
	clientSendMs := time.Now().UnixMilli() + simulatedSkewMs
	if err := connB.WriteJSON(IncomingMsg{Type: "sync_ping", ClientTsMs: clientSendMs}); err != nil {
		t.Fatalf("send sync_ping: %v", err)
	}
	pong := readMsg(t, connB)
	if pong.Type != "sync_pong" {
		t.Fatalf("expected sync_pong, got %+v", pong)
	}
	clientRecvMs := time.Now().UnixMilli() + simulatedSkewMs
	rttMs := clientRecvMs - pong.ClientTsMs
	clockOffsetB := pong.ServerTimeMs + rttMs/2 - clientRecvMs
	if math.Abs(float64(clockOffsetB-450)) > 30 {
		t.Fatalf("NTP clock offset calibration drifted too much: got=%dms want=~450ms", clockOffsetB)
	}

	// 管理员将进度拖至 21:51 (1311.0s) 并以 1.5x 播放
	seekPos := 1311.0
	playing := true
	rate := 1.5
	if err := connA.WriteJSON(IncomingMsg{
		Type:         "ctrl_state",
		Action:       "seek",
		Playing:      &playing,
		PositionSec:  &seekPos,
		PlaybackRate: &rate,
	}); err != nil {
		t.Fatalf("send ctrl_state: %v", err)
	}

	syncA := readMsg(t, connA)
	syncB := readMsg(t, connB)
	if syncB.Type != "state_sync" || syncB.Operator != "管理员" || syncB.State.UpdatedByUserID != 1 {
		t.Fatalf("unexpected syncB: %+v", syncB)
	}
	if syncA.State.Version != syncB.State.Version {
		t.Fatalf("version mismatch: A=%d B=%d", syncA.State.Version, syncB.State.Version)
	}

	// 经过 300ms 真实播放后，比较 A 与 B 推算的时间轴进度
	time.Sleep(300 * time.Millisecond)
	realNowMs := time.Now().UnixMilli()
	expectedA := computeExpectedPos(*syncA.State, realNowMs, 0)
	expectedB := computeExpectedPos(*syncB.State, realNowMs+simulatedSkewMs, clockOffsetB)
	drift := math.Abs(expectedA - expectedB)
	t.Logf("300ms@1.5x timeline check: A=%.3fs, B=%.3fs, drift=%.4fs, rtt=%dms, offsetB=%dms", expectedA, expectedB, drift, rttMs, clockOffsetB)
	if drift > 0.05 {
		t.Fatalf("timeline drift too high: %.4fs > 0.05s", drift)
	}

	// 模拟 400ms 后无任何回环消息产生，确认 version 与 operator 仍为管理员
	time.Sleep(200 * time.Millisecond)
	snap := r.Snapshot(1)
	if snap.State.Version != syncA.State.Version || snap.State.UpdatedByUserID != 1 {
		t.Fatalf("unexpected ping-pong mutation: %+v", snap.State)
	}
}
