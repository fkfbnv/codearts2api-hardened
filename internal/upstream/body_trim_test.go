package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// dataURL 造一段体积可控的伪 base64 图片 data URL。
func dataURL(n int) string {
	const prefix = "data:image/jpeg;base64,"
	if n <= len(prefix) {
		n = len(prefix) + 1
	}
	return prefix + strings.Repeat("A", n-len(prefix))
}

// 开自动裁剪后，超限请求应把最旧的图换成占位文本并真正发出去。
func TestAutoTrimDropsOldestMediaAndSends(t *testing.T) {
	var got []byte
	var called atomic.Bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = b
		called.Store(true)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, roleOnlyFrameForTest)
	}))
	defer backend.Close()

	c := NewWithChatEndpoint(time.Second, backend.URL)
	c.MaxChatBodyBytes = 200 << 10 // 200KB 小上限，方便造数据
	c.AutoTrimMedia = true

	// 3 张 150KB 的图，合计远超 200KB。最旧的 img-1 应被丢弃，img-3 必须留下。
	msgs := []ChatMessage{
		{Role: "user", Content: []map[string]any{
			{"type": "text", "text": "第一张"},
			{"type": "image_url", "image_url": map[string]any{"url": dataURL(150 << 10)}},
		}},
		{Role: "user", Content: []map[string]any{
			{"type": "text", "text": "第二张"},
			{"type": "image_url", "image_url": map[string]any{"url": dataURL(150 << 10)}},
		}},
		{Role: "user", Content: []map[string]any{
			{"type": "text", "text": "第三张"},
			{"type": "image_url", "image_url": map[string]any{"url": dataURL(150 << 10)}},
		}},
	}
	rc, err := c.ChatStreamWithOptions(context.Background(), "", msgs, "", SignCredential{}, "tester", "GLM-5.2", ChatOptions{}, false)
	if err != nil {
		t.Fatalf("auto trim should make the request fit, got %v", err)
	}
	defer rc.Close()
	_, _ = io.Copy(io.Discard, rc)

	if !called.Load() {
		t.Fatal("request should have reached the upstream after trimming")
	}
	if len(got) > 200<<10 {
		t.Fatalf("sent body still oversized: %d", len(got))
	}
	body := string(got)
	if !strings.Contains(body, mediaPartPlaceholder[:20]) {
		t.Fatalf("trimmed body should contain the placeholder text")
	}
	// 最新一张的尾段必须还在（用 key 位置的 base64 段做特征）。
	last := dataURL(150 << 10)
	if !strings.Contains(body, last[len(last)-64:]) {
		t.Fatal("the newest image must survive trimming")
	}
}

// 关掉开关时保持旧行为：直接回 BodyLimitError，不打上游。
func TestAutoTrimDisabledStillRejects(t *testing.T) {
	var called atomic.Bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Store(true)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, roleOnlyFrameForTest)
	}))
	defer backend.Close()

	c := NewWithChatEndpoint(time.Second, backend.URL)
	c.MaxChatBodyBytes = 200 << 10
	c.AutoTrimMedia = false

	msgs := []ChatMessage{{Role: "user", Content: []map[string]any{
		{"type": "image_url", "image_url": map[string]any{"url": dataURL(150 << 10)}},
		{"type": "image_url", "image_url": map[string]any{"url": dataURL(150 << 10)}},
	}}}
	_, err := c.ChatStreamWithOptions(context.Background(), "", msgs, "", SignCredential{}, "tester", "GLM-5.2", ChatOptions{}, false)
	var limitErr *BodyLimitError
	if !errors.As(err, &limitErr) {
		t.Fatalf("want BodyLimitError when auto trim off, got %T %v", err, err)
	}
	if called.Load() {
		t.Fatal("oversized body must not reach the upstream when auto trim is off")
	}
}

// 纯文本超限（没有媒体可丢）仍要报 413，不能假装救得回来。
func TestAutoTrimWithoutMediaStillRejects(t *testing.T) {
	var called atomic.Bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Store(true)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, roleOnlyFrameForTest)
	}))
	defer backend.Close()

	c := NewWithChatEndpoint(time.Second, backend.URL)
	c.MaxChatBodyBytes = 1024
	c.AutoTrimMedia = true

	msgs := []ChatMessage{{Role: "user", Content: strings.Repeat("x", 4096)}}
	_, err := c.ChatStreamWithOptions(context.Background(), "", msgs, "", SignCredential{}, "tester", "GLM-5.2", ChatOptions{}, false)
	var limitErr *BodyLimitError
	if !errors.As(err, &limitErr) {
		t.Fatalf("text-only oversized body should still return BodyLimitError, got %T %v", err, err)
	}
	if called.Load() {
		t.Fatal("oversized text-only body must not reach the upstream")
	}
}

// 只超一点点（一张图刚好能救）时，只丢必要数量，别把图全丢光。
func TestAutoTrimDropsMinimumNeeded(t *testing.T) {
	limit := int64(400 << 10)
	body := map[string]any{
		"messages": []map[string]any{
			{"role": "user", "content": []map[string]any{
				{"type": "image_url", "image_url": map[string]any{"url": dataURL(150 << 10)}},
			}},
			{"role": "user", "content": []map[string]any{
				{"type": "image_url", "image_url": map[string]any{"url": dataURL(150 << 10)}},
			}},
			{"role": "user", "content": []map[string]any{
				{"type": "image_url", "image_url": map[string]any{"url": dataURL(150 << 10)}},
			}},
		},
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(raw)) <= limit {
		t.Fatalf("fixture should start oversized: %d", len(raw))
	}
	out, dropped, ok := trimInlineMedia(body, limit, raw)
	if !ok {
		t.Fatal("trim should succeed")
	}
	if dropped != 1 {
		t.Fatalf("only one image needs to go, dropped %d", dropped)
	}
	if int64(len(out)) > limit {
		t.Fatalf("trimmed body still over limit: %d > %d", len(out), limit)
	}
	// 前两张保留、第三张被丢（旧→新顺序）。
	refs := collectMediaRefs(body)
	if len(refs) != 2 {
		t.Fatalf("expected 2 images left, got %d", len(refs))
	}
	if refs[0].msgIdx != 1 || refs[1].msgIdx != 2 {
		t.Fatalf("newest images should survive: %+v", refs)
	}
}