package upstream

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// jpegDataURL 生成一张真的可解码 JPEG data URL（噪点图，压缩率差，便于造体积）。
func jpegDataURL(w, h int, seed int) string {
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := uint8((x*37 + y*101 + seed*13) % 256)
			im.SetRGBA(x, y, color.RGBA{v, uint8((int(v) * 7) % 256), uint8((int(v) * 13) % 256), 255})
		}
	}
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, im, &jpeg.Options{Quality: 95})
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

// pngDataURL 生成带透明的 PNG，验证透明区域被合成到白底而不是变黑。
func pngDataURL(w, h int) string {
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	// 左半边全透明，右半边黑
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x >= w/2 {
				im.SetRGBA(x, y, color.RGBA{0, 0, 0, 255})
			}
		}
	}
	var buf bytes.Buffer
	_ = pngEncodeForTest(&buf, im)
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestDownscaleToFitShrinksLongestSide(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 896, 2000))
	dst := downscaleToFit(src, 1024)
	b := dst.Bounds()
	if b.Dx() >= 896 || b.Dy() >= 2000 {
		t.Fatalf("should shrink: got %dx%d", b.Dx(), b.Dy())
	}
	if b.Dy() != 1024 {
		t.Fatalf("longest side should be 1024, got %dx%d", b.Dx(), b.Dy())
	}
	// 宽高比保持（896/2000 = 0.448）
	ratio := float64(b.Dx()) / float64(b.Dy())
	if ratio < 0.43 || ratio > 0.47 {
		t.Fatalf("aspect ratio drifted: %f", ratio)
	}
}

func TestDownscaleToFitLeavesSmallImagesAlone(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 100, 200))
	dst := downscaleToFit(src, 1024)
	if dst != src {
		t.Fatal("image already smaller than maxDim must be returned unchanged")
	}
}

// 超限时应该先压图（图还在），而不是立刻丢。
func TestShrinkBeforeDroppingKeepsImages(t *testing.T) {
	var got []byte
	var called atomic.Bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = io.ReadAll(r.Body)
		called.Store(true)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, roleOnlyFrameForTest)
	}))
	defer backend.Close()

	c := NewWithChatEndpoint(time.Second, backend.URL)
	c.AutoTrimMedia = true

	// 先估一张图多大，再把上限设到「装不下原图、压缩后装得下」的区间
	one := jpegDataURL(900, 1600, 1)
	oneLen := len(one)
	c.MaxChatBodyBytes = int64(oneLen) * 3 / 2 // 1.5 张原图的量
	msgs := []ChatMessage{
		{Role: "user", Content: []map[string]any{
			{"type": "text", "text": "图一"}, {"type": "image_url", "image_url": map[string]any{"url": one}},
		}},
		{Role: "user", Content: []map[string]any{
			{"type": "text", "text": "图二"}, {"type": "image_url", "image_url": map[string]any{"url": jpegDataURL(900, 1600, 2)}},
		}},
	}
	rc, err := c.ChatStreamWithOptions(context.Background(), "", msgs, "", SignCredential{}, "t", "GLM-5.2", ChatOptions{}, false)
	if err != nil {
		t.Fatalf("shrink should make it fit, got %v", err)
	}
	defer rc.Close()
	_, _ = io.Copy(io.Discard, rc)
	if !called.Load() {
		t.Fatal("request should reach upstream")
	}
	if int64(len(got)) > c.MaxChatBodyBytes {
		t.Fatalf("still oversized: %d > %d", len(got), c.MaxChatBodyBytes)
	}
	body := string(got)
	if strings.Contains(body, mediaPartPlaceholder[:20]) {
		t.Fatal("images should be shrunk, NOT dropped, when shrinking is enough")
	}
	if strings.Count(body, "data:image/jpeg;base64,") != 2 {
		t.Fatalf("both images should survive as jpeg: %d", strings.Count(body, "data:image/jpeg;base64,"))
	}
}

// 纯文本超限：没有图可压，仍要报 BodyLimitError。
func TestShrinkNoMediaFallsBackToLimitError(t *testing.T) {
	var called atomic.Bool
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Store(true)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, roleOnlyFrameForTest)
	}))
	defer backend.Close()

	c := NewWithChatEndpoint(time.Second, backend.URL)
	c.MaxChatBodyBytes = 2048
	c.AutoTrimMedia = true

	msgs := []ChatMessage{{Role: "user", Content: strings.Repeat("x", 8192)}}
	_, err := c.ChatStreamWithOptions(context.Background(), "", msgs, "", SignCredential{}, "t", "GLM-5.2", ChatOptions{}, false)
	var limitErr *BodyLimitError
	if !errors.As(err, &limitErr) {
		t.Fatalf("text-only oversized must be BodyLimitError, got %T %v", err, err)
	}
	if called.Load() {
		t.Fatal("must not reach upstream")
	}
}

// 压不动（上限小到任何压缩都救不了）时，退回丢弃路径。
func TestShrinkInsufficientFallsBackToTrim(t *testing.T) {
	var got []byte
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, roleOnlyFrameForTest)
	}))
	defer backend.Close()

	c := NewWithChatEndpoint(time.Second, backend.URL)
	c.AutoTrimMedia = true
	c.MaxChatBodyBytes = 40 << 10 // 太小，压缩后 2 张也装不下 → 必须丢

	msgs := []ChatMessage{
		{Role: "user", Content: []map[string]any{
			{"type": "image_url", "image_url": map[string]any{"url": jpegDataURL(900, 1600, 3)}},
		}},
		{Role: "user", Content: []map[string]any{
			{"type": "image_url", "image_url": map[string]any{"url": jpegDataURL(900, 1600, 4)}},
		}},
	}
	rc, err := c.ChatStreamWithOptions(context.Background(), "", msgs, "", SignCredential{}, "t", "GLM-5.2", ChatOptions{}, false)
	if err != nil {
		t.Fatalf("trim fallback should succeed, got %v", err)
	}
	defer rc.Close()
	_, _ = io.Copy(io.Discard, rc)
	if int64(len(got)) > c.MaxChatBodyBytes {
		t.Fatalf("still oversized: %d", len(got))
	}
	if !strings.Contains(string(got), mediaPartPlaceholder[:20]) {
		t.Fatal("should have dropped at least one image when shrinking is insufficient")
	}
}

// Anthropic source 形状的图也要能压，并且压完仍是合法形状。
func TestShrinkAnthropicSourceShape(t *testing.T) {
	url := jpegDataURL(900, 1600, 5)
	_, b64, _ := splitDataURL(url)
	body := map[string]any{
		"messages": []map[string]any{
			{"role": "user", "content": []map[string]any{
				{"type": "image", "source": map[string]any{
					"type": "base64", "media_type": "image/jpeg", "data": b64,
				}},
			}},
		},
	}
	raw, _ := json.Marshal(body)
	_, originals := collectInlineOriginals(body)
	if len(originals) != 1 {
		t.Fatalf("should collect anthropic source image, got %d", len(originals))
	}
	limit := int64(len(raw)) * 6 / 10
	out, touched, ok := shrinkToLimit(body, limit, raw)
	if !ok {
		t.Fatalf("shrink should fit (touched=%d)", touched)
	}
	if int64(len(out)) > limit {
		t.Fatalf("still oversized: %d > %d", len(out), limit)
	}
	var parsed map[string]any
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatal(err)
	}
	msgs := parsed["messages"].([]any)
	parts := msgs[0].(map[string]any)["content"].([]any)
	src := parts[0].(map[string]any)["source"].(map[string]any)
	if src["type"] != "base64" || src["media_type"] != "image/jpeg" || src["data"] == nil {
		t.Fatalf("source shape broken: %+v", src)
	}
}

// 透明 PNG 压成 JPEG 时，透明区必须变白而不是变黑。
func TestShrinkTransparentPngFlattensOnWhite(t *testing.T) {
	src := pngDataURL(200, 200)
	out, ok := shrinkDataURL(src, 100, 80)
	if !ok {
		t.Fatal("shrink should succeed")
	}
	if !strings.HasPrefix(out, "data:image/jpeg;base64,") {
		t.Fatalf("re-encoded output must be jpeg, got %q", out[:40])
	}
	_, b64, _ := splitDataURL(out)
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	im, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	// 左上角原本全透明，合成白底后应接近白色（允许 JPEG 压缩误差）
	r, g, b, _ := im.At(5, 5).RGBA()
	if r>>8 < 235 || g>>8 < 235 || b>>8 < 235 {
		t.Fatalf("transparent area should be white, got (%d,%d,%d)", r>>8, g>>8, b>>8)
	}
}
func pngEncodeForTest(w io.Writer, im image.Image) error {
	return png.Encode(w, im)
}

// 年龄策略：只压最旧的那几张，最新一张必须保持原样（模型正在看它）。
func TestShrinkSparesNewestImage(t *testing.T) {
	// 三张同样大小的图，上限设成「压掉一张刚好进线」
	urls := []string{jpegDataURL(800, 1400, 11), jpegDataURL(800, 1400, 12), jpegDataURL(800, 1400, 13)}
	body := map[string]any{"messages": []map[string]any{}}
	msgs := body["messages"].([]map[string]any)
	for _, u := range urls {
		msgs = append(msgs, map[string]any{
			"role": "user",
			"content": []map[string]any{
				{"type": "text", "text": "图"},
				{"type": "image_url", "image_url": map[string]any{"url": u}},
			},
		})
	}
	body["messages"] = msgs
	raw, _ := json.Marshal(body)
	// 上限设为原体积的 85%，一张压狠点就够
	limit := int64(len(raw)) * 85 / 100

	out, touched, ok := shrinkToLimit(body, limit, raw)
	if !ok {
		t.Fatalf("should fit (touched=%d, got %d, limit %d)", touched, len(out), limit)
	}
	if touched == 0 {
		t.Fatal("should have compressed at least the oldest image")
	}
	// 解析回来比对三张图
	var parsed map[string]any
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatal(err)
	}
	pmsgs := parsed["messages"].([]any)
	var gotLen []int
	for _, m := range pmsgs {
		parts := m.(map[string]any)["content"].([]any)
		u := parts[1].(map[string]any)["image_url"].(map[string]any)["url"].(string)
		gotLen = append(gotLen, len(u))
	}
	// 最后一张（最新）必须还是原长
	if gotLen[2] != len(urls[2]) {
		t.Fatalf("newest image must stay untouched: %d vs %d", gotLen[2], len(urls[2]))
	}
	// 越旧压得越狠：第 0 张 <= 第 1 张
	if gotLen[0] > gotLen[1] {
		t.Fatalf("oldest should be compressed at least as hard: %v", gotLen)
	}
}
