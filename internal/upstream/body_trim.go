package upstream

import (
	"encoding/json"
	"fmt"
	"strings"
)

// mediaPartPlaceholder 丢弃一张内联图片/视频后写回的替代文本。
//
// 必须让模型知道「这里原来有图、是被网关拿掉的」，否则它会以为图丢了、
// 反复重新 Read 同一个文件，反而把上下文再撑大。
const mediaPartPlaceholder = "[原有一条内联图片/视频已被网关丢弃：本会话历史超过上游请求体硬上限" +
	"（10MiB），为了这次请求能发出去，从最旧的消息开始移除了媒体附件。若仍需该内容，请重新读取对应文件。]"

// mediaPartTypes 上游认得的媒体分片类型（imageContentParts 归一化后的形状）。
var mediaPartTypes = map[string]bool{
	"image_url":   true,
	"image":       true,
	"video_url":   true,
	"video":       true,
	"input_video": true,
}

// mediaPartRef 指向 messages[i].content[j] 的一个媒体分片。
type mediaPartRef struct {
	msgIdx  int
	partIdx int
	size    int // 该分片单独序列化后的字节数
}

// mediaKey 定位一个媒体分片。
type mediaKey struct {
	msgIdx  int
	partIdx int
}

// collectInlineOriginals 按「旧→新」顺序收集所有内联图片分片的原始 data URL。
//
// 返回的 slice 保序（供裁选用），map 供按位置回查（供压缩用）。
// 只收「能解码成 data URL」的图；http(s) 远程图上游自己下载，不计入体积博弈。
func collectInlineOriginals(body map[string]any) ([]mediaPartRef, map[mediaKey]string) {
	msgs, _ := body["messages"].([]map[string]any)
	var refs []mediaPartRef
	originals := map[mediaKey]string{}
	for i, m := range msgs {
		parts, ok := m["content"].([]map[string]any)
		if !ok {
			continue
		}
		for j, p := range parts {
			if !isMediaPart(p) {
				continue
			}
			url := mediaURLOf(p)
			if !strings.HasPrefix(url, "data:") {
				continue
			}
			size := 0
			if b, err := json.Marshal(p); err == nil {
				size = len(b)
			}
			refs = append(refs, mediaPartRef{msgIdx: i, partIdx: j, size: size})
			originals[mediaKey{msgIdx: i, partIdx: j}] = url
		}
	}
	return refs, originals
}

// mediaURLOf 从一个媒体分片里取出内联 data URL（支持 image_url/source/dataUrl 形状）。
func mediaURLOf(p map[string]any) string {
	for _, k := range []string{"image_url", "imageUrl", "image", "video_url"} {
		switch v := p[k].(type) {
		case string:
			if v != "" {
				return v
			}
		case map[string]any:
			for _, kk := range []string{"url", "dataUrl"} {
				if s, _ := v[kk].(string); s != "" {
					return s
				}
			}
		}
	}
	for _, k := range []string{"dataUrl", "url"} {
		if s, _ := p[k].(string); s != "" {
			return s
		}
	}
	if src, ok := p["source"].(map[string]any); ok {
		if s, _ := src["dataUrl"].(string); s != "" {
			return s
		}
		if s, _ := src["url"].(string); s != "" {
			return s
		}
		if data, _ := src["data"].(string); data != "" {
			mt, _ := src["media_type"].(string)
			if mt == "" {
				mt = "image/png"
			}
			return "data:" + mt + ";base64," + data
		}
	}
	if data, ok := p["data"].(string); ok && data != "" {
		mt, _ := p["mediaType"].(string)
		if mt == "" {
			mt = "image/png"
		}
		return "data:" + mt + ";base64," + data
	}
	return ""
}

// jsonMarshal 包一层，便于测试替换。
func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

// trimInlineMedia 在请求体超限时，从最旧的消息开始把内联图片/视频分片替换成占位文本，
// 直到序列化后不超 limit。
//
// raw 是调用方已经 marshal 过的 body（避免重复序列化 10MB）。
// 返回新的 raw、丢弃的分片数；ok=false 表示体里没有可丢的媒体，或丢完仍超限。
//
// 为什么从最旧开始：Agent 会话里最新一两张图通常是「正在看的那张」，丢它等于让
// 模型瞎掉；老的截图多半已经被结论吸收过，丢了损失最小。
func trimInlineMedia(body map[string]any, limit int64, raw []byte) (out []byte, dropped int, ok bool) {
	if int64(len(raw)) <= limit {
		return raw, 0, false
	}
	// 每轮重新收集，因为替换会改变下标；轮数以「媒体数量 + 2」封顶，避免死循环。
	for round := 0; round < 64; round++ {
		refs := collectMediaRefs(body)
		if len(refs) == 0 {
			return nil, dropped, false
		}
		// 估算本轮要丢几张：按 raw 超出的字节数 + 余量，逐张累加分片体积。
		// 占位文本本身也占字节，所以每张的净收益是 size - len(placeholder)。
		need := int64(len(raw)) - limit + 4096 // 4KB 余量吸收 JSON 转义与字段开销
		var saved int64
		n := 0
		for _, r := range refs {
			net := int64(r.size - len(mediaPartPlaceholder))
			if net <= 0 {
				net = 1 // 极小分片也要计一次，避免原地打转
			}
			saved += net
			n++
			if saved >= need {
				break
			}
		}
		if n == 0 {
			return nil, dropped, false
		}
		if n > len(refs) {
			n = len(refs)
		}
		if !applyMediaTrim(body, refs[:n]) {
			return nil, dropped, false
		}
		dropped += n
		out, err := json.Marshal(body)
		if err != nil {
			return nil, dropped, false
		}
		raw = out
		if int64(len(raw)) <= limit {
			return raw, dropped, true
		}
	}
	// 媒体全丢光仍超限：交给调用方报 BodyLimitError，别再装作能救。
	return raw, dropped, false
}

// collectMediaRefs 按「旧→新」顺序收集所有内联媒体分片。
// 顺序：消息下标升序，同一条消息内分片下标升序。
func collectMediaRefs(body map[string]any) []mediaPartRef {
	msgs, _ := body["messages"].([]map[string]any)
	var refs []mediaPartRef
	for i, m := range msgs {
		parts, ok := m["content"].([]map[string]any)
		if !ok {
			continue
		}
		for j, p := range parts {
			if !isMediaPart(p) {
				continue
			}
			size := 0
			if b, err := json.Marshal(p); err == nil {
				size = len(b)
			}
			refs = append(refs, mediaPartRef{msgIdx: i, partIdx: j, size: size})
		}
	}
	return refs
}

// isMediaPart 判断分片是否是内联媒体。
// 类型名优先；同时防一手「类型名不认识但 URL 里塞着 data: base64」的变体。
func isMediaPart(p map[string]any) bool {
	if typ, _ := p["type"].(string); mediaPartTypes[typ] {
		return true
	}
	for _, k := range []string{"image_url", "imageUrl", "image", "video_url", "videoUrl", "source"} {
		switch v := p[k].(type) {
		case string:
			if strings.HasPrefix(v, "data:") {
				return true
			}
		case map[string]any:
			for _, kk := range []string{"url", "dataUrl", "data"} {
				if s, _ := v[kk].(string); strings.HasPrefix(s, "data:") {
					return true
				}
			}
		}
	}
	return false
}

// applyMediaTrim 把 refs 指向的分片就地替换成占位文本分片。
// 同一消息里多个分片一起替换时下标不会漂移（只改内容不改长度），可以按下标批量处理。
func applyMediaTrim(body map[string]any, refs []mediaPartRef) bool {
	msgs, _ := body["messages"].([]map[string]any)
	if len(msgs) == 0 {
		return false
	}
	for _, r := range refs {
		if r.msgIdx < 0 || r.msgIdx >= len(msgs) {
			return false
		}
		m := msgs[r.msgIdx]
		parts, ok := m["content"].([]map[string]any)
		if !ok || r.partIdx < 0 || r.partIdx >= len(parts) {
			return false
		}
		parts[r.partIdx] = map[string]any{"type": "text", "text": mediaPartPlaceholder}
	}
	return true
}

// describeTrim 生成一条给日志用的摘要。
func describeTrim(original, final int64, dropped int) string {
	return fmt.Sprintf("inline media trimmed: dropped %d part(s), body %d -> %d bytes",
		dropped, original, final)
}