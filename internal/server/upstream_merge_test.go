package server

import (
	"testing"
	"time"

	"codearts2api/internal/auth"
	"codearts2api/internal/pool"
	"codearts2api/internal/upstream"
)

// v1.0.7 移植上游 #21/#23 的回归测试：平台故障与客户端参数错误不罚账号。

func TestWAFBlockedClassify(t *testing.T) {
	cases := []struct {
		msg  string
		want upstreamErrorKind
	}{
		{"codearts api code=502 http=502 msg=inferhub.maas.003002002.502 CloudWAF 访问被拦截", errKindWAFBlocked},
		{"codearts error code=inferhub.maas.003002002.502 msg=访问被拦截", errKindWAFBlocked},
		// 只有错误码、无 WAF 特征：不误判，落未知兜底。
		{"codearts error code=inferhub.maas.003002002.502 msg=internal error", errKindUnknown},
		{"codearts error code=InferHub.001001014.400 msg=tool type invalid", errKindParamInvalid},
		{"codearts error code=InferHub.001001017.400 msg=length over limit", errKindParamInvalid},
		{"codearts error code=InferHub.001001028.400 msg=top_p cannot be zero", errKindParamInvalid},
	}
	for _, tc := range cases {
		if got, _ := classifyUpstreamMessage(tc.msg); got != tc.want {
			t.Errorf("classify(%q) = %v, want %v", tc.msg, got, tc.want)
		}
	}
}

// typed 401 即使正文带 WAF 文案也必须判 Auth（401 优先守卫）。
func TestTyped401BeatsWAFText(t *testing.T) {
	err := &upstream.ApiError{Code: 401, Status: 401, Message: "inferhub.maas.003002002.502 CloudWAF 访问被拦截"}
	if kind, _ := classifyUpstreamError(err); kind != errKindAuth {
		t.Fatalf("typed 401 + WAF 文案应判 Auth，got %v", kind)
	}
	// refresh_token 终态失效不被 401 守卫吞掉。
	err2 := &upstream.ApiError{Code: 401, Status: 401, Message: "STS5.1806 invalid refresh token"}
	if kind, _ := classifyUpstreamError(err2); kind != errKindAuthExpired {
		t.Fatalf("401 + refresh 失效应判 AuthExpired，got %v", kind)
	}
}

// WAF/网关瞬时/参数错误连发多次也不冷却账号、不下架模型。
func TestUpstreamMergeNoPenalty(t *testing.T) {
	a := &auth.Auth{UserID: "u-merge", UserName: "u-merge", AccessKeyID: "AK", SecretAccessKey: "SK", CloudDragonTok: "ST"}
	p, err := pool.New([]*auth.Auth{a}, pool.Config{}, "")
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(Config{Pool: p, Upstream: upstream.New(time.Second), ErrCooldown: time.Minute, ErrThreshold: 1})
	errs := []*upstream.ApiError{
		{Code: 502, Status: 502, Message: "inferhub.maas.003002002.502 CloudWAF 访问被拦截"},
		{Code: 502, Status: 502, Message: "InferHub.APIG.0101.404 The API does not exist or has not been published"},
		{Code: 400, Status: 400, Message: "InferHub.001001014.400 tool type invalid"},
		{Code: 400, Status: 400, Message: "InferHub.001001017.400 length over limit"},
		{Code: 400, Status: 400, Message: "InferHub.001001028.400 top_p cannot be zero"},
	}
	for i := 0; i < 3; i++ {
		for _, e := range errs {
			if h.handleUpstreamError(nil, p.Get("u-merge"), "glm-5.3-flash", e) {
				t.Errorf("%v 不应返回 true（下架模型）", e)
			}
		}
	}
	if !p.Healthy("u-merge") {
		t.Fatal("WAF/网关瞬时/参数错误不得冷却账号")
	}
	if st, _ := modelAvailability("u-merge", "glm-5.3-flash"); st == availUnusable {
		t.Fatal("不得把模型记成不可用")
	}
}
