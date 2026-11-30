package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRequestLogPersistsAndRestores(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recent.jsonl")

	l1 := newRequestLog(3, path)
	base := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		l1.add(requestEntry{Time: base.Add(time.Duration(i) * time.Second), Model: "m", Status: 200})
	}
	// 落盘应为 5 行（追加式），恢复只取最近 3 条。
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read jsonl: %v", err)
	}
	if got := len(splitNonEmptyLines(raw)); got != 5 {
		t.Fatalf("expected 5 appended lines, got %d", got)
	}

	l2 := newRequestLog(3, path)
	snap := l2.snapshot(10)
	if len(snap) != 3 {
		t.Fatalf("expected 3 restored entries, got %d", len(snap))
	}
	// snapshot 新→旧：最新应是第 5 条（偏移 4s）。
	if !snap[0].Time.Equal(base.Add(4 * time.Second)) {
		t.Fatalf("newest restored entry wrong: %v", snap[0].Time)
	}
}

func TestRequestLogCompactsOnLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recent.jsonl")
	l1 := newRequestLog(2, path)
	for i := 0; i < 6; i++ {
		l1.add(requestEntry{Time: time.Now().Add(time.Duration(i) * time.Second), Model: "m"})
	}
	// 6 行 > 2*cap(4)，重新加载应压实到 cap 行。
	_ = newRequestLog(2, path)
	raw, _ := os.ReadFile(path)
	if got := len(splitNonEmptyLines(raw)); got > 2 {
		t.Fatalf("expected compaction to <=2 lines, got %d", got)
	}
}

func TestAvailabilityCachePersistsAndRestores(t *testing.T) {
	path := filepath.Join(t.TempDir(), "avail.json")
	// 重置全局状态（包级缓存跨测试共享）。
	origPath := availCachePath
	origKey := availability.byKey
	defer func() {
		availCachePath = origPath
		availability.byKey = origKey
	}()

	setAvailabilityCachePath(path)
	availability.Lock()
	availability.byKey = map[string]availEntry{}
	availability.Unlock()
	markUnusable("acct1", "GLM-5.3", "not registered")
	markUsable("acct1", "deepseek-v4.1-flash")

	var disk map[string]availEntryJSON
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read cache: %v", err)
	}
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(disk) != 2 {
		t.Fatalf("expected 2 persisted entries, got %d", len(disk))
	}

	// 清空内存后从盘恢复。
	availability.byKey = map[string]availEntry{}
	setAvailabilityCachePath(path)
	st, reason := modelAvailability("acct1", "glm-5.3")
	if st != availUnusable || reason != "not registered" {
		t.Fatalf("restore unusable failed: state=%d reason=%q", st, reason)
	}
	if st, _ := modelAvailability("acct1", "deepseek-v4.1-flash"); st != availUsable {
		t.Fatalf("restore usable failed: state=%d", st)
	}
}
