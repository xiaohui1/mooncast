package server

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"mooncast/internal/database"
)

func TestSecuritySecretsInit(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	if err := db.EnsureSecuritySecrets(ctx); err != nil {
		t.Fatalf("EnsureSecuritySecrets: %v", err)
	}
	jwt1, _ := db.GetSetting(ctx, "jwt_secret")
	hmac1, _ := db.GetSetting(ctx, "stream_hmac_secret")
	if len(jwt1) != 64 || len(hmac1) != 64 {
		t.Fatalf("expected 64-char hex secrets, got len(jwt)=%d len(hmac)=%d", len(jwt1), len(hmac1))
	}
	if jwt1 == hmac1 {
		t.Fatalf("jwt_secret and stream_hmac_secret should differ")
	}

	// 再次调用不应覆盖已有密钥
	if err := db.EnsureSecuritySecrets(ctx); err != nil {
		t.Fatalf("EnsureSecuritySecrets 2nd call: %v", err)
	}
	jwt2, _ := db.GetSetting(ctx, "jwt_secret")
	hmac2, _ := db.GetSetting(ctx, "stream_hmac_secret")
	if jwt1 != jwt2 || hmac1 != hmac2 {
		t.Fatalf("existing secrets were overwritten")
	}
}

func TestSecurityFIDAccess(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	itemID, err := db.InsertMediaItem(ctx, &database.MediaItem{
		UserID: 2, MediaType: "tv", Title: "TestShow", QuarkDirFID: "dir_u2",
	})
	if err != nil {
		t.Fatalf("insert media item: %v", err)
	}
	if _, err := db.InsertMediaEpisode(ctx, &database.MediaEpisode{
		MediaItemID: itemID, SeasonNum: 1, EpisodeNum: 1, QuarkFID: "fid_u2_ep1", FileName: "ep1.mkv",
	}); err != nil {
		t.Fatalf("insert media episode: %v", err)
	}

	if err := db.CreatePreviewSession(ctx, &database.PreviewSession{
		ID:             "sess_1",
		UserID:         0,
		VisitorID:      "vis_abc",
		ShareURL:       "https://pan.quark.cn/s/demo",
		QuarkTmpDirFID: "tmp_dir",
		PrimaryFID:     "fid_guest_1",
		FileName:       "demo.mp4",
		ShareFIDMap:    map[string]database.SavedPreviewFile{"sh2": {FID: "fid_guest_2"}},
		Status:         "active",
		LastHeartbeat:  time.Now().Unix(),
		CreatedAt:      time.Now().Unix(),
	}); err != nil {
		t.Fatalf("create preview session: %v", err)
	}

	// 用户 2 访问自己的剧集 -> 允许
	if ok, err := db.HasFIDAccess(ctx, "fid_u2_ep1", 2, ""); err != nil || !ok {
		t.Fatalf("expected user 2 access own episode, got ok=%v err=%v", ok, err)
	}
	// 用户 3 或陌生游客访问用户 2 的剧集 -> 拒绝
	if ok, err := db.HasFIDAccess(ctx, "fid_u2_ep1", 3, "vis_other"); err != nil || ok {
		t.Fatalf("expected user 3 denied, got ok=%v err=%v", ok, err)
	}
	// 游客 vis_abc 访问自己预览会话主文件与切换文件 -> 允许
	if ok, err := db.HasFIDAccess(ctx, "fid_guest_1", 0, "vis_abc"); err != nil || !ok {
		t.Fatalf("expected guest access primary fid, got ok=%v err=%v", ok, err)
	}
	if ok, err := db.HasFIDAccess(ctx, "fid_guest_2", 0, "vis_abc"); err != nil || !ok {
		t.Fatalf("expected guest access mapped fid, got ok=%v err=%v", ok, err)
	}
	// 其他游客访问 vis_abc 的预览文件 -> 拒绝
	if ok, err := db.HasFIDAccess(ctx, "fid_guest_1", 0, "vis_other"); err != nil || ok {
		t.Fatalf("expected other guest denied, got ok=%v err=%v", ok, err)
	}
}

func TestSecurityLoginRateLimiter(t *testing.T) {
	lim := newLoginRateLimiter()
	now := time.Now()
	for i := 0; i < loginMaxFailures-1; i++ {
		lim.RecordFailure("10.0.0.1", now)
		if locked, _ := lim.IsLocked("10.0.0.1", now); locked {
			t.Fatalf("should not lock before %d failures", loginMaxFailures)
		}
	}
	lim.RecordFailure("10.0.0.1", now)
	if locked, _ := lim.IsLocked("10.0.0.1", now); !locked {
		t.Fatalf("expected locked after %d failures", loginMaxFailures)
	}
	// 冷却后解锁
	if locked, _ := lim.IsLocked("10.0.0.1", now.Add(loginLockout+time.Second)); locked {
		t.Fatalf("expected unlocked after lockout duration")
	}
	// 登录成功清零
	lim.RecordFailure("10.0.0.2", now)
	lim.RecordSuccess("10.0.0.2")
	if locked, _ := lim.IsLocked("10.0.0.2", now); locked {
		t.Fatalf("expected unlocked after success")
	}
}

func TestSecurityCaptcha(t *testing.T) {
	store := newCaptchaStore()
	id, img, code := store.Generate()
	if id == "" || len(code) != 4 || img == "" {
		t.Fatalf("invalid captcha generated")
	}
	// 错误验证码应失败且立即消费防爆破
	if store.Verify(id, "WRONG") {
		t.Fatalf("expected wrong code rejected")
	}
	if store.Verify(id, code) {
		t.Fatalf("expected consumed captcha rejected on replay")
	}
	// 正确验证码（不区分大小写）应通过且不可重放
	id2, _, code2 := store.Generate()
	if !store.Verify(id2, " "+code2+" ") {
		t.Fatalf("expected valid code accepted")
	}
	if store.Verify(id2, code2) {
		t.Fatalf("expected replay rejected")
	}
}
