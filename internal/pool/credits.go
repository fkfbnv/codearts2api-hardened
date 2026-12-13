package pool

import (
	"context"
	"fmt"
	"sync"
	"time"

	"codearts2api/internal/upstream"
)

// CreditTTL 积分快照缓存时长：面板打开走缓存，避免每次开页都打上游。
// 余额变化慢（调用扣分/签到），5 分钟足够；「校验账号」按钮强制刷新。
const CreditTTL = 5 * time.Minute

// RefreshCredits 拉取单个账号的积分余额（上游 statistics/plugin，移植自
// HITZY2002/codearts2api）。快照只保存在内存；失败保留上一份成功快照。
func (p *Pool) RefreshCredits(ctx context.Context, name string) *upstream.CreditStat {
	a := p.Get(name)
	if a == nil {
		return nil
	}
	a.mu.Lock()
	client, authz := a.Client, a.Auth
	a.mu.Unlock()
	if client == nil || authz == nil {
		return nil
	}
	token, ak, sk := authz.Credentials()
	st, _, err := client.CreditStatistics(ctx, upstream.SignCredential{
		SecurityToken: token, AccessKeyID: ak, SecretAccessKey: sk,
	})
	a.mu.Lock()
	defer a.mu.Unlock()
	if err == nil && st == nil {
		err = fmt.Errorf("upstream returned empty credit snapshot")
	}
	if err != nil {
		msg := err.Error()
		if len(msg) > 160 {
			msg = msg[:160]
		}
		a.creditsErr = msg
		return a.creditsStat
	}
	a.creditsErr = ""
	a.creditsStat = st
	return st
}

// RefreshCreditsStale 并发刷新所有过期快照（TTL 内直接复用）。
func (p *Pool) RefreshCreditsStale(ctx context.Context) {
	p.refreshCredits(ctx, false)
}

// RefreshCreditsAll 强制刷新所有启用账号的快照，忽略 TTL。
func (p *Pool) RefreshCreditsAll(ctx context.Context) {
	p.refreshCredits(ctx, true)
}

func (p *Pool) refreshCredits(ctx context.Context, force bool) {
	var wg sync.WaitGroup
	for _, a := range p.Accounts() {
		a.mu.Lock()
		st := a.creditsStat
		enabled := !a.disabled
		name := a.Name
		a.mu.Unlock()
		fresh := st != nil && time.Since(time.Unix(st.FetchedAt, 0)) < CreditTTL
		if !enabled || (fresh && !force) {
			continue
		}
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			c, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			p.RefreshCredits(c, name)
		}(name)
	}
	wg.Wait()
}

// CreditsRemainTotal 全部账号最近一次成功快照的剩余积分合计；
// 从未查到过返回 ok=false（面板显示未查询，不伪造 0）。
func (p *Pool) CreditsRemainTotal() (remain float64, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, a := range p.accounts {
		a.mu.Lock()
		if a.creditsStat != nil {
			remain += a.creditsStat.Remain
			ok = true
		}
		a.mu.Unlock()
	}
	return remain, ok
}
