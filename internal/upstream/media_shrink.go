package upstream

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png" // 注册 PNG 解码器
	"strings"
)

// shrinkToLimit 按「越旧压得越狠、最新尽量保原样」的策略降体积，直到进线。
//
// 为什么不是一刀切：Agent 会话里最新那一两张图几乎总是模型正在看的那张，
// 把它压糊了等于让它瞎掉；而十几轮之前的老截图大多已被结论吸收过，糊一点无所谓。
// 所以按「年龄」分配压缩预算：最新一张完全不压，倒数第二张起逐级加狠。
//
// 返回 (新 raw, 压过的分片数, ok)。ok=true 表示已降到 limit 之内；
// ok=false 时调用方应回退到「丢弃最旧的图」——有些请求根本不是图撑大的
// （超长工具输出），压缩帮不上忙。
func shrinkToLimit(body map[string]any, limit int64, raw []byte) ([]byte, int, bool) {
	refs, originals := collectInlineOriginals(body)
	if len(refs) == 0 {
		return raw, 0, false
	}
	// refs 是「旧 → 新」顺序（collectInlineOriginals 按消息下标升序）。
	// 逐张从**最旧**开始往上加码：第 1 张压到最狠，第 2 张次之……最新一张不动。
	//
	// 每轮只动一张，重算一次体积；一旦进线立刻停，避免把还能保住的图也压了。
	cur := raw
	touched := 0
	for i := 0; i < len(refs); i++ {
		if int64(len(cur)) <= limit {
			return cur, touched, true
		}
		// 越靠前（越旧）越狠：i=0 用最狠档，往后逐级减轻，最新那张只做最轻档。
		idx := len(shrinkPasses) - 1 - i
		if idx < 0 {
			idx = 0
		}
		stage := shrinkPasses[idx]
		key := mediaKey{msgIdx: refs[i].msgIdx, partIdx: refs[i].partIdx}
		origURL, ok := originals[key]
		if !ok {
			continue
		}
		if !shrinkOneAt(body, refs[i], origURL, stage) {
			continue
		}
		touched++
		next, err := jsonMarshal(body)
		if err != nil {
			return cur, touched, false
		}
		cur = next
	}
	if int64(len(cur)) <= limit {
		return cur, touched, true
	}
	return cur, touched, false
}

// shrinkOneAt 把指定的一个分片按 stage 压缩，就地写回。
func shrinkOneAt(body map[string]any, ref mediaPartRef, origURL string, stage shrinkStage) bool {
	msgs, _ := body["messages"].([]map[string]any)
	if ref.msgIdx < 0 || ref.msgIdx >= len(msgs) {
		return false
	}
	parts, ok := msgs[ref.msgIdx]["content"].([]map[string]any)
	if !ok || ref.partIdx < 0 || ref.partIdx >= len(parts) {
		return false
	}
	// 该分片可能已被替换成占位文本，跳过。
	if !isMediaPart(parts[ref.partIdx]) {
		return false
	}
	newURL, ok := shrinkDataURL(origURL, stage.maxDim, stage.quality)
	if !ok || len(newURL) >= len(origURL) {
		return false
	}
	putMediaURL(parts[ref.partIdx], newURL)
	return true
}

// describeShrink 生成压缩摘要。
func describeShrink(original, final int64, parts int) string {
	return fmt.Sprintf("inline media shrunk: recompressed %d part(s), body %d -> %d bytes",
		parts, original, final)
}

// shrinkStage 一级压缩参数。maxDim 是「最长边压到多少像素」（只缩不放），
// quality 是 JPEG 编码质量。
type shrinkStage struct {
	maxDim  int
	quality int
}

// shrinkPasses 超限后的压缩梯度：从「几乎看不出区别」逐级加狠。
//
// 依据 2026-11-20 实测（896×2000 的手机截图，原图 143–175KB base64）：
//
//	q75 + 1280 → 约 55–70%   字迹清晰，几乎无损观感
//	q70 + 1024 → 约 30–40%   文字仍可读，是性价比最好的一档
//	q60 + 768  → 约 20%      明显变糊，只作兜底
//
// 逐级往上走，任一级进线就停——这样能保住的图就别压太狠。
var shrinkPasses = []shrinkStage{
	{maxDim: 1280, quality: 75},
	{maxDim: 1024, quality: 70},
	{maxDim: 768, quality: 60},
}

// shrinkDataURL 把 data:image/...;base64,... 解码、降采样、重编码成 JPEG。
// 原图已经比目标小就原样返回（ok=false，让调用方跳过）。
func shrinkDataURL(dataURL string, maxDim, quality int) (string, bool) {
	header, b64, ok := splitDataURL(dataURL)
	if !ok {
		return "", false
	}
	_ = header
	rawBytes, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", false
	}
	src, _, err := image.Decode(bytes.NewReader(rawBytes))
	if err != nil {
		return "", false
	}
	dst := downscaleToFit(src, maxDim)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, flattenOnWhite(dst), &jpeg.Options{Quality: quality}); err != nil {
		return "", false
	}
	encoded := base64.StdEncoding.EncodeToString(buf.Bytes())
	// JPEG 一律标 image/jpeg：原图可能是 PNG，重编码后格式变了，
	// 沿用原 MIME 会让部分上游按 PNG 去解而失败。
	return "data:image/jpeg;base64," + encoded, true
}

// splitDataURL 拆出 ("data:image/png;base64", "iVBOR...")。
func splitDataURL(s string) (header, payload string, ok bool) {
	if !strings.HasPrefix(s, "data:") {
		return "", "", false
	}
	comma := strings.IndexByte(s, ',')
	if comma < 0 {
		return "", "", false
	}
	header = s[:comma]
	if !strings.Contains(header, ";base64") {
		return "", "", false
	}
	return header, s[comma+1:], true
}

// downscaleToFit 把最长边压到 maxDim；本来就够小则原样返回。
// 采用面积平均（box filter）：缩小时比最近邻干净，比双线性少振铃，适合截图文本。
func downscaleToFit(src image.Image, maxDim int) image.Image {
	if maxDim <= 0 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return src
	}
	long := w
	if h > long {
		long = h
	}
	if long <= maxDim {
		return src
	}
	nw := w * maxDim / long
	nh := h * maxDim / long
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		y0 := b.Min.Y + y*h/nh
		y1 := b.Min.Y + (y+1)*h/nh
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < nw; x++ {
			x0 := b.Min.X + x*w/nw
			x1 := b.Min.X + (x+1)*w/nw
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var r, g, bl, al, n uint64
			for yy := y0; yy < y1 && yy < b.Max.Y; yy++ {
				for xx := x0; xx < x1 && xx < b.Max.X; xx++ {
					cr, cg, cb, ca := src.At(xx, yy).RGBA()
					// 预乘 alpha 的 RGBA() 返回的是已乘 alpha 的值，
					// 直接累加会在半透明区域偏暗，所以先还原再算。
					if ca > 0 && ca < 0xffff {
						cr = cr * 0xffff / ca
						cg = cg * 0xffff / ca
						cb = cb * 0xffff / ca
					}
					r += uint64(cr)
					g += uint64(cg)
					bl += uint64(cb)
					al += uint64(ca)
					n++
				}
			}
			if n == 0 {
				n = 1
			}
			dst.SetRGBA(x, y, color.RGBA{
				R: uint8(r / n >> 8),
				G: uint8(g / n >> 8),
				B: uint8(bl / n >> 8),
				A: uint8(al / n >> 8),
			})
		}
	}
	return dst
}

// flattenOnWhite 把带 alpha 的图合成到白底。JPEG 不支持透明，
// 直接把 alpha 丢掉会让透明区域变黑（截图里的浅色区域会整片发黑）。
func flattenOnWhite(src image.Image) image.Image {
	if _, ok := src.(*image.RGBA); !ok {
		return src
	}
	b := src.Bounds()
	opaque := true
	for y := b.Min.Y; y < b.Max.Y && opaque; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if _, _, _, a := src.At(x, y).RGBA(); a < 0xffff {
				opaque = false
				break
			}
		}
	}
	if opaque {
		return src
	}
	dst := image.NewRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := src.At(x, y).RGBA()
			if a == 0 {
				dst.SetRGBA(x, y, color.RGBA{255, 255, 255, 255})
				continue
			}
			if a < 0xffff {
				r = r * 0xffff / a
				g = g * 0xffff / a
				bl = bl * 0xffff / a
			}
			// 与白底按 alpha 混合
			af := float64(a) / 65535.0
			mix := func(c uint32) uint8 {
				v := float64(c>>8)*af + 255*(1-af)
				if v > 255 {
					v = 255
				}
				return uint8(v)
			}
			dst.SetRGBA(x, y, color.RGBA{mix(r), mix(g), mix(bl), 255})
		}
	}
	return dst
}

// putMediaURL 把新 URL 写回分片，保持原有分片形状（image_url / source.data 等）。
func putMediaURL(part map[string]any, newURL string) {
	switch v := part["image_url"].(type) {
	case string:
		part["image_url"] = newURL
		return
	case map[string]any:
		v["url"] = newURL
		return
	}
	if v, ok := part["imageUrl"].(map[string]any); ok {
		v["url"] = newURL
		return
	}
	if _, ok := part["imageUrl"].(string); ok {
		part["imageUrl"] = newURL
		return
	}
	if v, ok := part["image"].(map[string]any); ok {
		v["url"] = newURL
		return
	}
	if _, ok := part["image"].(string); ok {
		part["image"] = newURL
		return
	}
	if _, ok := part["dataUrl"].(string); ok {
		part["dataUrl"] = newURL
		return
	}
	// Anthropic 形状：{"source":{"type":"base64","media_type":...,"data":...}}
	if src, ok := part["source"].(map[string]any); ok {
		mime, b64, ok2 := splitDataURL(newURL)
		if ok2 {
			if strings.Contains(mime, "image/") {
				src["media_type"] = "image/jpeg"
			}
			src["data"] = b64
			src["type"] = "base64"
			delete(src, "url")
			delete(src, "dataUrl")
		}
		return
	}
	// 兜底：退化成标准 image_url 形状，比保持原样（超大）好。
	part["type"] = "image_url"
	part["image_url"] = map[string]any{"url": newURL}
}