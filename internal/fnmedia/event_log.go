package fnmedia

import (
	"strings"
	"sync"
	"time"
)

type LogEntry struct {
	ID        int64  `json:"id"`
	Time      string `json:"time"`
	Unix      int64  `json:"unix"`
	Level     string `json:"level"`
	Stage     string `json:"stage"`
	Client    string `json:"client"`
	Method    string `json:"method"`
	Path      string `json:"path"`
	Status    int    `json:"status"`
	ElapsedMs int64  `json:"elapsed_ms"`
	Message   string `json:"message"`
}

type EventLog struct {
	mu       sync.RWMutex
	capacity int
	entries  []LogEntry
	head     int
	count    int
	nextID   int64
}

func NewEventLog(capacity int) *EventLog {
	if capacity <= 0 {
		capacity = 200
	}
	return &EventLog{
		capacity: capacity,
		entries:  make([]LogEntry, capacity),
	}
}

func (l *EventLog) Add(entry LogEntry) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.nextID++
	entry.ID = l.nextID

	now := time.Now()
	if entry.Unix == 0 {
		entry.Unix = now.Unix()
	}
	if entry.Time == "" {
		entry.Time = now.Format("15:04:05")
	}
	if entry.Level == "" {
		entry.Level = "info"
	}

	if l.count < l.capacity {
		idx := (l.head + l.count) % l.capacity
		l.entries[idx] = entry
		l.count++
		return
	}

	l.entries[l.head] = entry
	l.head = (l.head + 1) % l.capacity
}

func (l *EventLog) List(level string, limit int) []LogEntry {
	l.mu.RLock()
	defer l.mu.RUnlock()

	filter := level != "" && level != "all"
	result := make([]LogEntry, 0, l.count)

	for i := 0; i < l.count; i++ {
		idx := (l.head + l.count - 1 - i) % l.capacity
		entry := l.entries[idx]
		if filter && entry.Level != level {
			continue
		}
		result = append(result, entry)
		if limit > 0 && len(result) >= limit {
			break
		}
	}

	return result
}

func (l *EventLog) Clear() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.head = 0
	l.count = 0
}

func DetectClient(ua string) string {
	if ua == "" {
		return "Unknown"
	}

	lower := strings.ToLower(ua)

	iosMarkers := []string{"iphone", "ipad", "ios", "cfnetwork", "avfoundation", "darwin"}
	for _, marker := range iosMarkers {
		if strings.Contains(lower, marker) {
			return "iOS"
		}
	}

	if strings.Contains(lower, "com.trim.tv") || strings.Contains(lower, "trim.tv") {
		return "TV"
	}

	if strings.Contains(lower, "com.trim") ||
		strings.Contains(lower, "dart:") ||
		strings.Contains(lower, "flutter") ||
		strings.Contains(lower, "android") {
		return "Android"
	}

	if strings.Contains(lower, "mozilla/") {
		return "Web"
	}

	return "Client"
}