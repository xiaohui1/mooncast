package room

import (
	"errors"
	"time"

	"mooncast/internal/database"
)

const (
	MaxRoomMembers = 5
	EmptyRoomTTL   = 3 * time.Minute
	IdleRoomTTL    = 6 * time.Hour
	PingInterval   = 25 * time.Second
	PongTimeout    = 60 * time.Second
	WriteTimeout   = 10 * time.Second
	SendBufSize    = 32
	MaxReadBytes   = 16 * 1024
)

var (
	ErrRoomNotFound = errors.New("房间不存在或已解散")
	ErrRoomFull     = errors.New("房间人数已满（5/5）")
	ErrForbidden    = errors.New("仅房主可执行此操作")
)

type RoomMember struct {
	UserID      int64  `json:"user_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"` // host | member
}

type RoomState struct {
	RoomID              string  `json:"room_id"`
	HostUserID          int64   `json:"host_user_id"`
	AllowMemberControl  bool    `json:"allow_member_control"`
	MaxMembers          int     `json:"max_members"`
	MediaItemID         int64   `json:"media_item_id"`
	EpisodeID           int64   `json:"episode_id"`
	FID                 string  `json:"fid"`
	EpisodeName         string  `json:"episode_name"`
	Playing             bool    `json:"playing"`
	PositionSec         float64 `json:"position_sec"`
	PlaybackRate        float64 `json:"playback_rate"`
	PreferredResolution string  `json:"preferred_resolution"`
	SubtitleKey         string  `json:"subtitle_key"`
	UpdatedAtMs         int64   `json:"updated_at_ms"`
	UpdatedByUserID     int64   `json:"updated_by_user_id"`
	Version             uint64  `json:"version"`
}

type RoomSnapshot struct {
	RoomID      string                  `json:"room_id"`
	SharePath   string                  `json:"share_path"`
	Role        string                  `json:"role"`
	State       RoomState               `json:"state"`
	Media       database.MediaItem      `json:"media"`
	Episodes    []database.MediaEpisode `json:"episodes"`
	Members     []RoomMember            `json:"members"`
	MemberCount int                     `json:"member_count"`
	MaxMembers  int                     `json:"max_members"`
	IsFull      bool                    `json:"is_full"`
}

// IncomingMsg 客户端上行 WS 信令
type IncomingMsg struct {
	Type                string   `json:"type"`
	ClientTsMs          int64    `json:"client_ts_ms,omitempty"`
	Action              string   `json:"action,omitempty"`
	Playing             *bool    `json:"playing,omitempty"`
	PositionSec         *float64 `json:"position_sec,omitempty"`
	PlaybackRate        *float64 `json:"playback_rate,omitempty"`
	EpisodeID           *int64   `json:"episode_id,omitempty"`
	PreferredResolution *string  `json:"preferred_resolution,omitempty"`
	SubtitleKey         *string  `json:"subtitle_key,omitempty"`
	AllowMemberControl  *bool    `json:"allow_member_control,omitempty"`
}

// OutgoingMsg 服务端下行 WS 信令
type OutgoingMsg struct {
	Type               string       `json:"type"`
	ServerTimeMs       int64        `json:"server_time_ms,omitempty"`
	ClientTsMs         int64        `json:"client_ts_ms,omitempty"`
	Role               string       `json:"role,omitempty"`
	State              *RoomState   `json:"state,omitempty"`
	Members            []RoomMember `json:"members,omitempty"`
	Count              int          `json:"count,omitempty"`
	MaxMembers         int          `json:"max_members,omitempty"`
	Operator           string       `json:"operator,omitempty"`
	Action             string       `json:"action,omitempty"`
	AllowMemberControl *bool        `json:"allow_member_control,omitempty"`
	Reason             string       `json:"reason,omitempty"`
	Code               string       `json:"code,omitempty"`
	Message            string       `json:"message,omitempty"`
}
