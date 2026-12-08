package fnmedia

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type PlayProgressRecord struct {
	ItemGUID  string `json:"item_guid"`
	TitleGUID string `json:"title_guid"`
	MediaGUID string `json:"media_guid,omitempty"`
	EpIndex   int    `json:"ep_index"`
	TS        int64  `json:"ts"`
	Duration  int64  `json:"duration"`
	UpdatedAt int64  `json:"updated_at"`
}

type playStateFile struct {
	Favorites []string                      `json:"favorites"`
	Watched   map[string]int64              `json:"watched"`
	History   map[string]PlayProgressRecord `json:"history"`
}

type titlesSnapshotFile struct {
	SavedAt int64           `json:"saved_at"`
	Titles  []*VirtualTitle `json:"titles"`
}

const (
	maxFavorites    = 500
	maxHistoryItems = 100
	flushInterval   = 10 * time.Second
)

type StateStore struct {
	mu            sync.RWMutex
	dataDir       string
	favorites     map[string]int64
	watched       map[string]int64
	history       map[string]PlayProgressRecord
	dirtyTitles   bool
	dirtyPlay     bool
	lastFlush     time.Time
	pendingTitles []*VirtualTitle
	flushMu       sync.Mutex
}

func newStateStore(dataDir string) *StateStore {
	s := &StateStore{
		favorites: make(map[string]int64),
		watched:   make(map[string]int64),
		history:   make(map[string]PlayProgressRecord),
	}
	if strings.TrimSpace(dataDir) != "" {
		s.dataDir = filepath.Join(dataDir, "fnmedia")
		s.loadPlayState()
	}
	return s
}

func (s *StateStore) loadPlayState() {
	if s.dataDir == "" {
		return
	}
	path := filepath.Join(s.dataDir, "playstate.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var pf playStateFile
	if err := json.Unmarshal(data, &pf); err != nil {
		return
	}
	now := time.Now().Unix()
	for i, guid := range pf.Favorites {
		if guid == "" {
			continue
		}
		s.favorites[guid] = now - int64(i)
	}
	if pf.Watched != nil {
		for k, v := range pf.Watched {
			s.watched[k] = v
		}
	}
	if pf.History != nil {
		for k, v := range pf.History {
			s.history[k] = v
		}
	}
}

func writeJSONAtomic(path string, v any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *StateStore) tryAsyncFlush() {
	s.mu.Lock()
	if s.dataDir == "" {
		s.mu.Unlock()
		return
	}
	if !s.dirtyTitles && !s.dirtyPlay {
		s.mu.Unlock()
		return
	}
	if time.Since(s.lastFlush) < flushInterval {
		s.mu.Unlock()
		return
	}
	s.lastFlush = time.Now()
	s.mu.Unlock()
	go s.doFlush()
}

func (s *StateStore) doFlush() {
	if s.dataDir == "" {
		return
	}
	s.flushMu.Lock()
	defer s.flushMu.Unlock()

	s.mu.Lock()
	dirtyTitles := s.dirtyTitles
	dirtyPlay := s.dirtyPlay
	pending := s.pendingTitles
	s.dirtyTitles = false
	s.dirtyPlay = false

	var titlesCopy []*VirtualTitle
	if dirtyTitles && len(pending) > 0 {
		titlesCopy = make([]*VirtualTitle, len(pending))
		copy(titlesCopy, pending)
	}

	var pf playStateFile
	if dirtyPlay {
		pf.Favorites = s.favoriteGUIDsLocked()
		pf.Watched = make(map[string]int64, len(s.watched))
		for k, v := range s.watched {
			pf.Watched[k] = v
		}
		pf.History = make(map[string]PlayProgressRecord, len(s.history))
		for k, v := range s.history {
			pf.History[k] = v
		}
	}
	s.mu.Unlock()

	if dirtyTitles && len(titlesCopy) > 0 {
		snap := titlesSnapshotFile{
			SavedAt: time.Now().Unix(),
			Titles:  titlesCopy,
		}
		if err := writeJSONAtomic(filepath.Join(s.dataDir, "titles.json"), snap); err != nil {
			s.mu.Lock()
			s.dirtyTitles = true
			s.mu.Unlock()
		}
	}

	if dirtyPlay {
		if err := writeJSONAtomic(filepath.Join(s.dataDir, "playstate.json"), pf); err != nil {
			s.mu.Lock()
			s.dirtyPlay = true
			s.mu.Unlock()
		}
	}
}

func (s *StateStore) ScheduleTitlesSave(titles []*VirtualTitle) {
	s.mu.Lock()
	s.pendingTitles = titles
	s.dirtyTitles = true
	s.mu.Unlock()
	s.tryAsyncFlush()
}

func (s *StateStore) LoadTitlesSnapshot() []*VirtualTitle {
	if s.dataDir == "" {
		return nil
	}
	path := filepath.Join(s.dataDir, "titles.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var snap titlesSnapshotFile
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil
	}
	return snap.Titles
}

func (s *StateStore) FlushNow() {
	if s.dataDir == "" {
		return
	}
	s.mu.Lock()
	s.lastFlush = time.Now()
	s.mu.Unlock()
	s.doFlush()
}

func (s *StateStore) Shutdown() {
	s.FlushNow()
}

func (s *StateStore) favoriteGUIDsLocked() []string {
	type pair struct {
		guid string
		ts   int64
	}
	pairs := make([]pair, 0, len(s.favorites))
	for guid, ts := range s.favorites {
		pairs = append(pairs, pair{guid, ts})
	}
	sort.Slice(pairs, func(i, j int) bool {
		return pairs[i].ts > pairs[j].ts
	})
	out := make([]string, len(pairs))
	for i, p := range pairs {
		out[i] = p.guid
	}
	return out
}

func (s *StateStore) evictOldestFavoriteLocked() {
	if len(s.favorites) < maxFavorites {
		return
	}
	var oldestGUID string
	var oldestTS int64
	first := true
	for guid, ts := range s.favorites {
		if first || ts < oldestTS {
			oldestGUID = guid
			oldestTS = ts
			first = false
		}
	}
	if oldestGUID != "" {
		delete(s.favorites, oldestGUID)
	}
}

func (s *StateStore) evictOldestHistoryLocked() {
	if len(s.history) <= maxHistoryItems {
		return
	}
	var oldestKey string
	var oldestAt int64
	first := true
	for key, rec := range s.history {
		if first || rec.UpdatedAt < oldestAt {
			oldestKey = key
			oldestAt = rec.UpdatedAt
			first = false
		}
	}
	if oldestKey != "" {
		delete(s.history, oldestKey)
	}
}

func (s *StateStore) SetFavorite(guid string, fav bool) {
	guid = strings.TrimSpace(guid)
	if guid == "" {
		return
	}
	s.mu.Lock()
	if fav {
		if _, exists := s.favorites[guid]; !exists {
			for len(s.favorites) >= maxFavorites {
				s.evictOldestFavoriteLocked()
			}
		}
		s.favorites[guid] = time.Now().Unix()
	} else {
		delete(s.favorites, guid)
	}
	s.dirtyPlay = true
	s.mu.Unlock()
	s.tryAsyncFlush()
}

func (s *StateStore) IsFavorite(guid string) bool {
	s.mu.RLock()
	_, ok := s.favorites[guid]
	s.mu.RUnlock()
	return ok
}

func (s *StateStore) ListFavorites() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.favoriteGUIDsLocked()
}

func (s *StateStore) SetWatched(guid string, watched bool) {
	guid = strings.TrimSpace(guid)
	if guid == "" {
		return
	}
	s.mu.Lock()
	if watched {
		s.watched[guid] = time.Now().Unix()
	} else {
		delete(s.watched, guid)
	}
	s.dirtyPlay = true
	s.mu.Unlock()
	s.tryAsyncFlush()
}

func (s *StateStore) IsWatched(guid string) bool {
	s.mu.RLock()
	_, ok := s.watched[guid]
	s.mu.RUnlock()
	return ok
}

func (s *StateStore) RecordPlay(rec PlayProgressRecord) {
	key := strings.TrimSpace(rec.ItemGUID)
	if key == "" {
		return
	}
	rec.UpdatedAt = time.Now().Unix()
	if rec.Duration > 0 && float64(rec.TS) >= float64(rec.Duration)*0.95 {
		s.mu.Lock()
		s.watched[key] = rec.UpdatedAt
		rec.TS = 0
		s.history[key] = rec
		for len(s.history) > maxHistoryItems {
			s.evictOldestHistoryLocked()
		}
		s.dirtyPlay = true
		s.mu.Unlock()
		s.tryAsyncFlush()
		return
	}
	s.mu.Lock()
	s.history[key] = rec
	for len(s.history) > maxHistoryItems {
		s.evictOldestHistoryLocked()
	}
	s.dirtyPlay = true
	s.mu.Unlock()
	s.tryAsyncFlush()
}

func (s *StateStore) DeletePlayRecord(guid string) {
	guid = strings.TrimSpace(guid)
	if guid == "" {
		return
	}
	s.mu.Lock()
	delete(s.history, guid)
	s.dirtyPlay = true
	s.mu.Unlock()
	s.tryAsyncFlush()
}

func (s *StateStore) GetPlayRecord(guid string) (PlayProgressRecord, bool) {
	s.mu.RLock()
	rec, ok := s.history[guid]
	s.mu.RUnlock()
	return rec, ok
}

func (s *StateStore) ListPlayRecords() []PlayProgressRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]PlayProgressRecord, 0, len(s.history))
	for _, rec := range s.history {
		if rec.TS > 0 {
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt > out[j].UpdatedAt
	})
	return out
}
